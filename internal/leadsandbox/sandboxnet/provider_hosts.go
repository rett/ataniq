package sandboxnet

// providerHosts are the tunnel hosts of [PolicyProviderOnly], of
// [PolicyProviderOnly1] and of [PolicyProviderSocket], in the order of their
// digest. The proxy opens each at port 443 only. The first is also the
// host of the refused port-80 check ([Policy.RefusedTunnels]).
//
// The rule of the list: a host that the provider itself operates and documents
// as an API or login endpoint. Never a third party's host, and never a host
// whose purpose is telemetry, error reports, updates or downloads. The
// security review signed this list. Any change of it, of its order too, is a
// new name of each policy that uses it (such as provider-only/3), each with a
// new egress revision, and a new review.
//
// What each host is for:
//
//   - api.anthropic.com is the provider's API: every model request, and the
//     account reads at the client's start. The proxy cannot separate the other
//     uses the provider puts on this name, such as feature flags, event
//     logging and file storage. The client has switches that ask it not to use
//     them. They are not a control against a misled lead: see the residual
//     risks.
//   - platform.claude.com renews the lead's login: the exchange, refresh and
//     revocation of its tokens. The provider's developer console is on the same
//     name, and the proxy cannot separate that either.
//
// Residual risks that this list leaves open. The proxy sees host names and
// decrypts nothing, so no list of names closes them:
//
//   - Another account of the provider. A misled lead can send the owner's
//     files and the login itself to another customer of the provider, with a
//     key that the injected text supplies. The provider's servers can then
//     pass data on to any site.
//   - The owner's own account beyond the model. A misled lead can use whatever
//     the login's scopes allow, such as uploads and sessions on the provider's
//     side with a network of their own. Only a narrower login closes this.
//   - Theft of the login. A stolen login works until it ends, and the first
//     refresh by either side ends the other's. A lead whose login suddenly
//     reads as expired can mean a theft, not only a fault.
//   - Loss of the login. A misled lead can use up or revoke its own login.
//   - The provider's routing. The proxy cannot see which host a request names
//     inside a tunnel. That a tunnel to a listed name reaches no other name of
//     the provider rests on the provider's servers.
//   - The client. Its switches are worth what the installed client is, and
//     nothing here shows that the client is the provider's own build.
var providerHosts = []string{
	"api.anthropic.com",
	"platform.claude.com",
}
