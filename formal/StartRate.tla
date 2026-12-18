------------------------------ MODULE StartRate ------------------------------
EXTENDS Integers, Sequences, FiniteSets

CONSTANTS RequestCount, Rate, Window, QueueLimit
ASSUME /\ RequestCount \in Nat
       /\ RequestCount > 0
       /\ Rate \in 1..RequestCount
       /\ Window \in Nat
       /\ Window > 0
       /\ QueueLimit \in 1..RequestCount

\* One enabled limiter, one account and one authorization identity.
\* The dial and response.create paths each run this algorithm against their
\* own budget. Commit marks the start boundary, not completion of network I/O.
\* Release can follow immediately (dial) or after dispatch returns (create).
\* Fixed settings and a finite one-shot workload omit retries, wait deadlines
\* and authorization revision changes.

Requests == 1..RequestCount
NoPermit == 0
Phases == {"new", "queued", "dispatching", "finished", "aborted"}

VARIABLES now, phase, queue, arrivals, permit, canceled, closeSize, launches
vars == <<now, phase, queue, arrivals, permit, canceled, closeSize, launches>>

Init ==
    /\ now = 0
    /\ phase = [r \in Requests |-> "new"]
    /\ queue = <<>>
    /\ arrivals = <<>>
    /\ permit = NoPermit
    /\ canceled = {}
    /\ closeSize = -1
    /\ launches = <<>>

Closed == closeSize # -1
Stopped(r) == Closed \/ r \in canceled
RecentStarts == SelectSeq(launches, LAMBDA entry: now - entry.at < Window)
Ready(r) == /\ Len(queue) > 0
            /\ Head(queue) = r
            /\ Len(RecentStarts) < Rate

Arrive(r) ==
    /\ phase[r] = "new"
    /\ IF Stopped(r) \/ Len(queue) >= QueueLimit
       THEN /\ phase' = [phase EXCEPT ![r] = "aborted"]
            /\ UNCHANGED <<queue, arrivals>>
       ELSE /\ phase' = [phase EXCEPT ![r] = "queued"]
            /\ queue' = Append(queue, r)
            /\ arrivals' = Append(arrivals, r)
    /\ UNCHANGED <<now, permit, canceled, closeSize, launches>>

Acquire(r) ==
    /\ ~Stopped(r)
    /\ Ready(r)
    /\ permit = NoPermit
    /\ permit' = r
    /\ UNCHANGED <<now, phase, queue, arrivals, canceled, closeSize, launches>>

Commit(r) ==
    /\ permit = r
    /\ ~Stopped(r)
    /\ Ready(r)
    /\ phase' = [phase EXCEPT ![r] = "dispatching"]
    /\ queue' = Tail(queue)
    /\ launches' = Append(launches, [request |-> r, at |-> now])
    /\ UNCHANGED <<now, arrivals, permit, canceled, closeSize>>

Release(r) ==
    /\ permit = r
    /\ phase[r] = "dispatching"
    /\ phase' = [phase EXCEPT ![r] = "finished"]
    /\ permit' = NoPermit
    /\ UNCHANGED <<now, queue, arrivals, canceled, closeSize, launches>>

Cancel(r) ==
    /\ phase[r] \in {"new", "queued"}
    /\ r \notin canceled
    /\ canceled' = canceled \cup {r}
    /\ UNCHANGED <<now, phase, queue, arrivals, permit, closeSize, launches>>

Abort(r) ==
    /\ phase[r] = "queued"
    /\ Stopped(r)
    /\ phase' = [phase EXCEPT ![r] = "aborted"]
    /\ queue' = SelectSeq(queue, LAMBDA queued: queued # r)
    /\ permit' = IF permit = r THEN NoPermit ELSE permit
    /\ UNCHANGED <<now, arrivals, canceled, closeSize, launches>>

Close ==
    /\ ~Closed
    /\ closeSize' = Len(launches)
    /\ UNCHANGED <<now, phase, queue, arrivals, permit, canceled, launches>>

\* Ignore idle time once every launch has aged out. Each launch can enable
\* at most Window ticks, so this preserves budget boundaries with finite time.
Tick ==
    /\ Len(RecentStarts) > 0
    /\ now' = now + 1
    /\ UNCHANGED <<phase, queue, arrivals, permit, canceled, closeSize, launches>>

Settled == \A r \in Requests: phase[r] \in {"finished", "aborted"}

Next ==
    \/ \E r \in Requests:
        Arrive(r) \/ Acquire(r) \/ Commit(r) \/ Release(r) \/ Cancel(r) \/ Abort(r)
    \/ Close
    \/ Tick
    \/ Settled /\ UNCHANGED vars

Spec == Init /\ [][Next]_vars /\ WF_vars(Next)

TypeOK ==
    /\ now \in 0..(RequestCount * Window)
    /\ phase \in [Requests -> Phases]
    /\ queue \in Seq(Requests)
    /\ arrivals \in Seq(Requests)
    /\ permit \in Requests \cup {NoPermit}
    /\ canceled \subseteq Requests
    /\ closeSize \in (-1)..RequestCount
    /\ launches \in Seq([request: Requests, at: 0..now])

SeqValues(seq) == {seq[i] : i \in DOMAIN seq}
LaunchOrder == [i \in DOMAIN launches |-> launches[i].request]
Started == SeqValues(LaunchOrder)

QueueConsistent ==
    /\ Len(queue) <= QueueLimit
    /\ Len(queue) = Cardinality(SeqValues(queue))
    /\ SeqValues(queue) = {r \in Requests: phase[r] = "queued"}

PermitConsistent ==
    /\ \A r \in Requests: phase[r] = "dispatching" => permit = r
    /\ permit # NoPermit => phase[permit] \in {"queued", "dispatching"}
    /\ Len(launches) = Cardinality(Started)
    /\ Started = {r \in Requests: phase[r] \in {"dispatching", "finished"}}

FIFO ==
    LET startedOrWaiting == LaunchOrder \o queue
        relevant == SeqValues(startedOrWaiting)
    IN startedOrWaiting = SelectSeq(arrivals, LAMBDA r: r \in relevant)

\* The distance between the first and last of any Rate + 1 starts must be
\* at least Window, including after the starts have aged out of RecentStarts.
RollingBudget ==
    \A i \in 1..(Len(launches) - Rate):
        launches[i + Rate].at - launches[i].at >= Window

CancellationFence == Started \cap canceled = {}
ClosureFence == Closed => Len(launches) = closeSize

\* Weak fairness advances the finite workload while any transition can move
\* it forward. A held permit eventually commits or aborts, or is released.
AllRequestsSettle == <>Settled

=============================================================================
