// Package unit is the node agent's unit supervisor: it starts each unit of a
// node in dependency order, gives it a notify socket and one cgroup v2 leaf,
// restarts it with backoff when it crashes or misses its watchdog, and stops,
// starts or restarts one unit at a time.
//
// A unit is started only after every unit named in its supervision.after is
// ready (it has sent READY=1 on its notify socket, or its process runs when
// its Readiness is ReadyOnStart), and a dependency cycle is refused; a unit that crashes more than its restart budget allows inside the
// budget's window is left down and reported. Stop, start and restart act on
// one unit and never on another unit or on the agent.
//
// Units are added and removed one at a time while the others run (Add,
// Remove). Each is launched by the Launcher of its class. Config.ExitHook runs
// each time a launch has ended, before the unit is launched again, and Report
// tells a unit's state, its last exit and how often it was launched again.
//
// A unit whose Definition has a Confinement runs with exactly the rights it
// names: ExecLauncher starts the agent's own binary again as a child step,
// which RunChild performs, and which gives itself those rights and then becomes
// the unit's program. A step that fails starts nothing. The binary that runs
// the supervisor calls RunChild first in its main.
package unit
