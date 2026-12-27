### Changed

- A node refuses every service manifest that names a `restartPolicy`, `Always`
  included, because it does not apply a restart policy yet (#3536, #3540). A
  deploy or a redeploy that names one is refused before anything is stored. A
  service stored earlier with `restartPolicy` `Always` keeps running until its
  next launch: `start`, `resume` and `restart` are then refused and leave it
  halted with the reason on its record, and `restart` stops the running
  instance first. To run it again, sign the manifest without `restartPolicy`
  and either `redeploy` it as a signed release, or `undeploy` the service and
  `deploy` the manifest: a `deploy` alone is refused while the name is still
  deployed. A manifest that names no `restartPolicy` is accepted as before. The
  `restart_policy` of a job is not affected.
