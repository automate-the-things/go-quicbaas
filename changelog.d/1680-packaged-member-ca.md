### Fixed

- The packaged systemd unit and container image of the fleet node now pass
  `--member-ca`, without which the daemon refused to start. An operator who
  installs the files by hand must also install `member-ca.crt`;
  `QUICBAAS_MEMBER_CA` changes its path for the unit (#1680).
