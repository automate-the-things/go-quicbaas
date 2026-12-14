### Security

- **Tenant DEK calls over REST no longer send key-protected data or the bearer in plaintext (#1653).** `Security().TenantDEK()` over REST refuses to send encrypt, decrypt, rewrap, rotate and retire to anything but the configured https origin and follows no redirect for them, so a same-origin 303 can no longer turn a rotate or retire into a status read that looks like success; status never sends the platform bearer over http or across hosts.
