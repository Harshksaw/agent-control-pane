# Product

What this is for, who it is for, and the rule that decides what gets built.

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

Milestone 1 read against it honestly: enrollment, heartbeat and
`status: online` kill none of the four. That is not a criticism of the work —
the protocol had to be right before anything could stand on it — but it is why
the repository is not yet a product. Nobody feels a device turning green.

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

The device protocol is not the product. It is the transport that makes
"machines you own" work through NAT.

## Who this is for

People who have already been burned. Someone who has never lost track of what
an agent did, never got a surprise bill, and never had an agent force-push
will not install this. The product is aimed at post-pain users, and the README
should open with the pain rather than the architecture.

Concretely: homelab and small-fleet operators, and teams whose code cannot
leave their own network.

## What we lose at, on purpose

Convenience, against hosted agents. Forever. Our users are choosing
inconvenience deliberately; competing on setup time is a lost fight that also
destroys the reasons they chose us.

## Build order is not demo order

Adoption is payoff minus friction. Today friction is Docker, `make`, a token,
and `sudo iptables`; the payoff at the end is a green dot.

The fix is not less friction. It is moving the payoff forward. The quickstart
must end with **a real supervised run on localhost** — one machine, no second
box, no tunnel, no enrollment ceremony. Give it a task, watch it work, watch it
stop at the budget, read the diff.

Devices, NAT and Cloudflare become the second page: what you read when you want
a second machine.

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

The strongest thing in this repository is not the hash chain. It is
`docs/threat-model.md` recording **"Measured: the sandbox can reach host port
22"**, and the unticked acceptance box in `docs/milestones.md` left unticked on
purpose.

That is rare in a category where everyone overclaims "secure agent execution",
and the people we want can smell overclaiming. Make it deliberate: ship a
*What this does not protect you from* section, and keep measuring rather than
assuming.

## Five ways this dies

1. **Plugin sprawl** — becomes a dashboard of dashboards. The zero-plugins rule
   in `architecture.md` is the guard. Enforce it violently.
2. **Second-system protocol** — polishing the spec before a second
   implementation exists. Until someone else implements it, it is a document we
   wrote for ourselves, and refining it is procrastination.
3. **Building for fifty machines** when users have three.
4. **Competing on convenience** with hosted agents.
5. **No payoff in the first ten minutes.**

## The spec, in one paragraph

> A single command brings up a hub on one machine. You point it at a repo, give
> it a task, and set a ceiling. An agent runs in a sandbox you can reason
> about, on a branch you can throw away. It asks before doing anything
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
