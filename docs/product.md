# Product

What this is for, who it is for, and the rule that decides what gets built.

> Recovered from commit `c793312`, written before the Phase 1 hub was replaced
> by the Go control plane. The strategy survived the rewrite; the vocabulary has
> been updated (hub → control plane, device → worker). It describes the goal,
> not the code. Where later decisions narrow it, see "Where the decisions
> narrow this" at the end (added 9 Nov 2026).

## The job to be done

> Give an agent a real task on a real machine, walk away, and not be afraid.

Nobody installs a control plane because they want a control plane. What is
being sold is relief from fear, and the fear decomposes into four:

| Fear | What kills it |
|------|---------------|
| It will burn $300 overnight | Budgets, enforced in tokens and wall clock |
| It will break something I cannot undo | Policy gates, isolation, worktree per run |
| I will come back and not know what happened | Transcript, diff, audit |
| It is wedged and I cannot tell or stop it | Liveness, leases, cancel |

**Rule: a feature that does not kill one of those four fears is a plugin.**

This holds up better than a milestone list, because it survives contact with
new ideas. Every proposal gets asked which fear it kills.

## Read against what exists today

Honestly: the worker protocol, heartbeats and a worker turning `online` kill
**none** of the four.

That is not a criticism of the work — the protocol had to be right before
anything could stand on it, and `Worker` versus `WorkerSession` is a decision
that would have been expensive to get wrong later. But it is the reason this
repository is not yet a product. Nobody feels a worker turning green.

The first feature that kills a fear is the one that ends the bootstrap.

**Update, 9 Nov 2026:** the live browser terminal, cancel, wall-clock
limits, the event ledger and the supervised-run backend (worktree per run,
approvals, diffs) now exist. The one-page review of a finished run does not
yet: it is the next step (roadmap §7, step 8).

## Where this sits

Agent harnesses split along two axes: who supplies the loop, and who supplies
the infrastructure it runs on.

| | Harness | Deployment |
|---|---|---|
| Claude Agent SDK | yes | **no — you host** |
| OpenHands, aider | yes | **no — you host** |
| Anthropic Managed Agents | yes | yes (theirs) |
| Hosted coding agents | yes | yes (theirs) |

Every self-hostable harness ships harness-only and leaves deployment as an
exercise. That empty cell is the product: **the deployment and supervision
plane for harness-only agent SDKs, on machines you own.**

The worker protocol is not the product. It is the transport that makes
"machines you own" work through NAT.

## Who this is for

People who have already been burned. Someone who has never lost track of what
an agent did, never got a surprise bill, and never had an agent force-push will
not install this. The product is aimed at post-pain users, and the README
should open with the pain rather than the architecture.

Concretely: homelab and small-fleet operators, and teams whose code cannot
leave their own network.

## What we lose at, on purpose

Convenience, against hosted agents. Forever. Our users are choosing
inconvenience deliberately; competing on setup time is a lost fight that also
destroys the reasons they chose us.

## Build order is not demo order

Adoption is payoff minus friction. Today the friction is five toolchains and a
Docker daemon; the payoff at the end is a status page with four green rows.

The fix is not less friction. It is moving the payoff forward. The quickstart
must end with **a real supervised run on localhost** — one machine, no second
box, no tunnel, no enrollment ceremony. Give it a task, watch it work, watch it
stop at the budget, read the diff.

Remote workers and NAT traversal become the second page: what you read when you
want a second machine.

Building the protocol first was right. Making it the first thing a user touches
is not.

## Where the craft budget goes

The review surface, not the execution.

Everyone can execute an agent. Almost nobody makes it comprehensible
afterwards. What decides whether someone runs a second task is coming back to a
finished run and understanding it in five seconds: what it was asked, what it
changed, what it cost, what it asked permission for, where it stopped.

If that one view is excellent the product is good even if everything around it
is rough. If it is a log tail with a spinner, this is a toy with good
internals.

## Honesty is a feature

The strongest thing in this repository is not the architecture enforcement. It
is the comment in the worker gateway that says plainly that any client which
can reach the port can register itself as a worker, and the first migration
refusing to create tables whose state model has not been settled yet.

That is rare in a category where everyone overclaims "secure agent execution",
and the people we want can smell overclaiming. Make it deliberate: ship a
*What this does not protect you from* section, and keep measuring rather than
assuming.

## Five ways this dies

1. **Plugin sprawl** — becomes a dashboard of dashboards. Guard it with the
   four-fears rule above: anything killing none of them is a plugin.
2. **Second-system protocol** — polishing the spec before a second
   implementation exists. Until someone else implements it, it is a document we
   wrote for ourselves, and refining it is procrastination.
3. **Building for fifty machines** when users have three.
4. **Competing on convenience** with hosted agents.
5. **No payoff in the first ten minutes.**

## The spec, in one paragraph

> A single command brings up a control plane on one machine. You point it at a
> repo, give it a task, and set a ceiling. An agent runs in a sandbox you can
> reason about, on a branch you can throw away. It asks before doing anything
> irreversible. It stops when it hits the ceiling. When you come back, one page
> tells you what it did, what it changed, and what it cost — and that record
> cannot be quietly edited, even by you.

Everything in this repository either serves that paragraph or is scaffolding
for something that does. Anything that serves neither is the next thing to cut.

## The measure

Not stars. Two numbers:

- what fraction of installs reach a **first completed supervised run**
- how many of those come back and start a **second** one

The first measures whether the demo works. The second measures whether the
product does.

## Where the decisions narrow this

Added 9 Nov 2026. The vision above stands; these decisions in
`docs/context/DECISIONS.md` say how far v1 goes:

- **Budgets:** wall clock is the only hard limit; a token limit is best
  effort and there is no money limit yet (D-025).
- **Liveness:** one writer per execution with fencing in the store, not a
  lease table (D-022).
- **The record:** append-only events, but not tamper-evident in v1 (D-028),
  so "cannot be quietly edited, even by you" is not yet true.
- **Isolation:** one cgroup per execution and a separate run user (D-026,
  D-049); this is not a sandbox.
- **Who runs the control plane:** hosted first at `cockpit.harshsaw.ca`
  with open sign-up (D-029). The "single command brings up a control plane"
  paragraph describes self-hosting, which is not the current goal; the
  machines the agents run on are still the user's own.
