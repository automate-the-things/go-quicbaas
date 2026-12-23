### Changed

- Dependabot groups its updates: `.github/dependabot.yml` gives npm, gomod,
  github-actions and docker one entry each, with one grouped pull request
  for version updates and one for security updates, checked weekly, in
  place of one pull request per package. Generated example output under
  `examples/orchestration/*/output` is left out (#2713).
