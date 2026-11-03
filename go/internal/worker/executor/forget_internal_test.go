package executor

import (
	"sync"
	"testing"
)

type countEnds struct {
	mu   sync.Mutex
	ends int
}

func (c *countEnds) SendEvent(string, Event)         {}
func (c *countEnds) SendApprovalAsked(string, Event) {}

func (c *countEnds) SendEnded(string, EndReport) {
	c.mu.Lock()
	c.ends++
	c.mu.Unlock()
}

// An end recorded while the execution is being forgotten, before the
// record says forgotten, is never handed to the sender.
func TestEndOfAnExecutionBeingForgottenIsNotSent(t *testing.T) {
	sender := &countEnds{}
	e := &Executor{cfg: Config{Sender: sender, InstanceID: "inst"}}
	rec := &Record{
		Dispatch:   Dispatch{ExecutionID: "exec_00000000000000000000000000"},
		State:      StateEnded,
		InstanceID: "inst",
		End:        &EndReport{LastSeq: 0},
	}
	x := newExecution(e, rec, releasedBuffer(0))
	x.forget = true
	x.maybeSendEnd()
	if sender.ends != 0 {
		t.Fatal("the end of an execution being forgotten was sent")
	}
	x.forget = false
	x.maybeSendEnd()
	if sender.ends != 1 {
		t.Fatal("the end was not sent once the execution was not being forgotten")
	}
}
