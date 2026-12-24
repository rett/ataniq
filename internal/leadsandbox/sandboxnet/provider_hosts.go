package sandboxnet

// providerHosts are the tunnel hosts of [PolicyProviderOnly], in the order
// of its digest. The real list is unknown here and is written by the task
// egress-hosts into this file of its own. It holds only hosts the provider
// itself operates and documents as API or login endpoints, never third-party
// telemetry or error-reporting hosts; the security review signs it. The two
// placeholders are under .invalid, so the policy is not ready while they
// stand. This policy does not stop the login from reaching another customer
// of the provider through a listed API host.
var providerHosts = []string{"provider-host-a.invalid", "provider-host-b.invalid"}
