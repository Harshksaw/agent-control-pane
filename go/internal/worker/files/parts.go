package files

import (
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	workerv1 "github.com/Harshksaw/agent-control-pane/go/gen/orchestrator/worker/v1"
	"github.com/Harshksaw/agent-control-pane/go/internal/transport/workerws"
)

// maxPartBytes caps proto.Size of the whole WorkerMessage for each part.
const maxPartBytes = workerws.MaxFilesPartBytes

// partSlack covers the length prefixes that grow as a part fills (the
// FilesReply's body and the WorkerMessage's files_reply), a few bytes each.
const partSlack = 16

// minContentRoom is the least room for file bytes the first part may have.
// Less means the request id and path leave no space, and the reply is
// refused rather than sent in thousands of parts.
const minContentRoom = 1 << 10

// frames turns a result into the frames that answer request id, in order,
// each at most maxPartBytes as an encoded WorkerMessage. Each carries its
// index in part, from 0; the last has last set; an error is a single final
// reply. Every reply the worker sends is
// built here and passes through sanitize.
func frames(id string, res result) []*workerv1.WorkerMessage {
	return framesWithin(id, res, maxPartBytes)
}

func framesWithin(id string, res result, maxPart int) []*workerv1.WorkerMessage {
	var replies []*workerv1.FilesReply
	switch {
	case res.listing != nil:
		// Sanitized before splitting, so parts are measured as they are sent.
		sanitize(res.listing.ProtoReflect())
		replies = listingParts(id, res.listing, maxPart)
	case res.content != nil:
		sanitize(res.content.ProtoReflect())
		replies = contentParts(id, res.content, maxPart)
	default:
		replies = []*workerv1.FilesReply{errorReply(id, res.err)}
	}
	out := make([]*workerv1.WorkerMessage, len(replies))
	for i, r := range replies {
		r.Last, r.Part = i == len(replies)-1, uint32(i)
		sanitize(r.ProtoReflect())
		out[i] = wrap(r)
		// The splitting above keeps to the cap; this holds it whatever a
		// part carries, such as a path or branch far longer than usual.
		if proto.Size(out[i]) > maxPart {
			e := failure(workerv1.FilesError_CODE_FAILED, "the reply does not fit the protocol's frames").err
			r := errorReply(id, e)
			r.Last = true
			sanitize(r.ProtoReflect())
			return []*workerv1.WorkerMessage{wrap(r)}
		}
	}
	return out
}

func wrap(r *workerv1.FilesReply) *workerv1.WorkerMessage {
	return &workerv1.WorkerMessage{Body: &workerv1.WorkerMessage_FilesReply{FilesReply: r}}
}

func errorReply(id string, e *workerv1.FilesError) *workerv1.FilesReply {
	return &workerv1.FilesReply{RequestId: id, Body: &workerv1.FilesReply_Error{Error: e}}
}

// room is how many bytes a part may still take once it holds skeleton,
// measured as the last part, which carries the most fields.
func room(id string, body func() *workerv1.FilesReply, maxPart int) int {
	r := body()
	r.RequestId, r.Last = id, true
	return maxPart - partSlack - proto.Size(wrap(r))
}

// listingParts splits a listing. The first part carries the folder's path,
// root, parent and git information; the last says whether it was cut.
func listingParts(id string, l *workerv1.DirectoryListing, maxPart int) []*workerv1.FilesReply {
	first := func() *workerv1.DirectoryListing {
		return &workerv1.DirectoryListing{Path: l.GetPath(), Root: l.GetRoot(), Parent: l.GetParent(), Git: l.GetGit()}
	}
	measure := func(skeleton func() *workerv1.DirectoryListing) int {
		return room(id, func() *workerv1.FilesReply {
			sk := skeleton()
			sk.Truncated = true
			return &workerv1.FilesReply{Body: &workerv1.FilesReply_Listing{Listing: sk}}
		}, maxPart)
	}
	roomFirst := measure(first)
	roomNext := measure(func() *workerv1.DirectoryListing { return &workerv1.DirectoryListing{} })

	cur, left := first(), roomFirst
	parts := []*workerv1.DirectoryListing{cur}
	for _, e := range l.GetEntries() {
		n := protowire.SizeTag(2) + protowire.SizeBytes(proto.Size(e))
		// A part holds at least one entry, except a first part whose other
		// fields leave no room for any.
		if n > left && (len(cur.Entries) > 0 || len(parts) == 1) {
			cur, left = &workerv1.DirectoryListing{}, roomNext
			parts = append(parts, cur)
		}
		cur.Entries = append(cur.Entries, e)
		left -= n
	}
	parts[len(parts)-1].Truncated = l.GetTruncated()

	out := make([]*workerv1.FilesReply, len(parts))
	for i, p := range parts {
		out[i] = &workerv1.FilesReply{RequestId: id, Body: &workerv1.FilesReply_Listing{Listing: p}}
	}
	return out
}

// contentParts splits a file's bytes. The first part carries the file's
// path, size, binary and truncated; every part carries bytes; the last also
// the hash of all of them.
func contentParts(id string, c *workerv1.FileContent, maxPart int) []*workerv1.FilesReply {
	dataField := protowire.SizeTag(3) + protowire.SizeVarint(uint64(maxPart))
	measure := func(skeleton *workerv1.FileContent) int {
		return room(id, func() *workerv1.FilesReply {
			sk := proto.Clone(skeleton).(*workerv1.FileContent)
			sk.Sha256 = c.GetSha256()
			return &workerv1.FilesReply{Body: &workerv1.FilesReply_Content{Content: sk}}
		}, maxPart) - dataField
	}
	first := &workerv1.FileContent{Path: c.GetPath(), Size: c.GetSize(), Binary: c.GetBinary(), Truncated: c.GetTruncated()}
	roomFirst := measure(first)
	roomNext := measure(&workerv1.FileContent{})
	if roomFirst < minContentRoom {
		e := failure(workerv1.FilesError_CODE_FAILED, "the file's reply does not fit the protocol's frames").err
		return []*workerv1.FilesReply{errorReply(id, e)}
	}

	data := c.GetData()
	n := min(len(data), roomFirst)
	first.Data, data = data[:n], data[n:]
	out := []*workerv1.FilesReply{{RequestId: id, Body: &workerv1.FilesReply_Content{Content: first}}}
	for len(data) > 0 {
		n := min(len(data), roomNext)
		part := &workerv1.FileContent{Data: data[:n]}
		data = data[n:]
		out = append(out, &workerv1.FilesReply{RequestId: id, Body: &workerv1.FilesReply_Content{Content: part}})
	}
	out[len(out)-1].GetContent().Sha256 = c.GetSha256()
	return out
}
