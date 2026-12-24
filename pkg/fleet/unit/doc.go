// Package unit is the node agent's unit supervisor: it starts each unit of a
// node in dependency order, gives it a notify socket and one cgroup v2 leaf,
// restarts it with backoff when it crashes or misses its watchdog, and stops,
// starts or restarts one unit at a time.
//
// A unit is started only after every unit named in its supervision.after is
// ready (it has sent READY=1 on its notify socket), and a dependency cycle is
// refused; a unit that crashes more than its restart budget allows inside the
// budget's window is left down and reported. Stop, start and restart act on
// one unit and never on another unit or on the agent.
package unit
