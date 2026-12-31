### Added

- The unit supervisor's process launcher starts every unit with
  no-new-privileges and, when its definition has one, its seccomp profile. A
  profile that the build cannot install refuses the unit. A command that cannot
  be executed fails the launch, with the reason, instead of counting as an exit
  of the unit (#3366).
