### Changed

- **Breaking:** a quoted value in a policy condition is a JSON string in double
  quotes, for example `subject.attributes.department == "engineering"`. A
  value in single quotes is no longer accepted. Change stored policies that
  use single quotes before the upgrade: a stored policy that cannot be parsed
  keeps the policies of every tenant from being loaded. (#2833)

### Fixed

- Creating or updating a policy whose condition cannot be parsed is refused
  with 400 (`InvalidArgument` over gRPC), and the answer gives the reason and
  the byte offset. Nothing is stored. It was answered as a server error
  before. (#2833)
- When a stored policy prevents the policies from being loaded, a policy write
  fails with a server error that shows nothing of that policy; the server log
  names it. (#2833)
