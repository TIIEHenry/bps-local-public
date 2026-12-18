------------------------------ MODULE Admission ------------------------------
EXTENDS Naturals, FiniteSets

CONSTANT RequestCount
ASSUME RequestCount \in (Nat \ {0})

Requests == 1..RequestCount
VARIABLES phase, stopping, cancelled
vars == <<phase, stopping, cancelled>>

\* A batch for one account with one slot. Request 1 already holds the lease.
\* The remaining requests are queued in increasing order of request number.
Init ==
    /\ phase = [i \in Requests |-> IF i = 1 THEN "active" ELSE "waiting"]
    /\ stopping = FALSE
    /\ cancelled = {}

StopService ==
    /\ ~stopping
    /\ stopping' = TRUE
    /\ UNCHANGED <<phase, cancelled>>

\* A request context can be cancelled before or after the service context.
CancelRequest(i) ==
    /\ phase[i] # "done"
    /\ i \notin cancelled
    /\ cancelled' = cancelled \cup {i}
    /\ UNCHANGED <<phase, stopping>>

\* Releasing the slot and dispatching its next ticket share the admission lock.
\* Reservation records a ready ticket. Only confirmation returns a lease.
ReleaseAndDispatch(i) ==
    LET freed == [phase EXCEPT ![i] = "done"]
        waiting == {j \in Requests : freed[j] = "waiting"}
    IN IF stopping \/ waiting = {}
       THEN freed
       ELSE LET head == CHOOSE j \in waiting : \A k \in waiting : j <= k
            IN [freed EXCEPT ![head] = "reserved"]

Finish(i) ==
    /\ phase[i] = "active"
    /\ phase' = ReleaseAndDispatch(i)
    /\ UNCHANGED <<stopping, cancelled>>

Withdraw(i) ==
    /\ phase[i] = "waiting"
    /\ (stopping \/ i \in cancelled)
    /\ phase' = [phase EXCEPT ![i] = "done"]
    /\ UNCHANGED <<stopping, cancelled>>

ResolveReservation(i) ==
    /\ phase[i] = "reserved"
    /\ phase' = IF stopping \/ i \in cancelled
                THEN ReleaseAndDispatch(i)
                ELSE [phase EXCEPT ![i] = "active"]
    /\ UNCHANGED <<stopping, cancelled>>

Drained == \A i \in Requests : phase[i] = "done"
RequestStep ==
    \E i \in Requests : CancelRequest(i) \/ Finish(i) \/ Withdraw(i) \/ ResolveReservation(i)
Next == StopService \/ RequestStep \/ (Drained /\ UNCHANGED vars)

\* After stopping, assume pending requests and active cleanup can progress.
\* Every request step advances this finite batch, so weak fairness of their
\* disjunction suffices. The service does not have to stop.
Spec == Init /\ [][Next]_vars /\ WF_vars(stopping /\ RequestStep)

TypeOK ==
    /\ phase \in [Requests -> {"waiting", "reserved", "active", "done"}]
    /\ stopping \in BOOLEAN
    /\ cancelled \subseteq Requests

Active == {i \in Requests : phase[i] = "active"}
Reserved == {i \in Requests : phase[i] = "reserved"}
OneOwner == Cardinality(Active \cup Reserved) <= 1
NoLateReservation == [][stopping => Reserved' \subseteq Reserved]_vars
NoLateConfirmation == [][stopping => Active' \subseteq Active]_vars
NoCancelledConfirmation == [][(Active' \ Active) \cap cancelled = {}]_vars
EventuallyDrained == stopping ~> Drained
=============================================================================
