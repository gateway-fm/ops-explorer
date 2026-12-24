# OPS V2 wallet links

The selected `ops-v2` privacy build has a **Wallets** page. It uses the existing
opaque app session; the OPS bearer stays on the server. The page displays only
this OPS identity's active, signature-verified links.

The Explorer holds a read-only OPS token. Linking and unlinking change the OPS
account, so they happen in the OPS account page: **Manage wallet links in OPS**
opens it at the OPS origin from the approved setup. OPS refuses link and unlink
requests made with the Explorer's token. After changing links in OPS, use
**Refresh links** to read the current state.

The BFF exposes exactly this route:

| Method | App route | Native OPS route |
| --- | --- | --- |
| GET | `/api/eth/addresses` | `/api/v2/eth/addresses` |

The request has an empty body and no query. The native own-list response is an
array of `{address,verifiedAt,proofVersion:2}`; it has no inferred system-link
records. Responses are limited to 1 MiB and the route deadline to five seconds
or an earlier parent deadline. The native ENS route and V1 wallet aliases are
not forwarded.

Each call checks the captured app session before contacting the fixed approved
OPS origin and again before releasing private response bytes. A response
prepared for the original Actor is withheld after an app-session change; it
never uses the next Actor's token. App logout does not itself revoke the OPS
token.

The SSO callback response-order availability limit described in
[app sessions](ops-v2-app-sessions.md) still applies: concurrent sign-ins can
require a fresh sign-in when a delayed response installs an older invalid handle.
