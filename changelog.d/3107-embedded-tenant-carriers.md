### Security

- An in-process (embedded) SDK call now reads the authenticated go-quicbaas subject's tenant as a tenant carrier, next to the go-qrdb identity, the go-qrdb tenant binding and `transport.ContextWithTenant`. A call whose carriers name different tenants is refused with a permission error before any service runs, so it never acts for whichever carrier is read first. A call whose only carrier is the subject now acts for the subject's tenant, not the transport's default tenant or the system tenant (#3107).
