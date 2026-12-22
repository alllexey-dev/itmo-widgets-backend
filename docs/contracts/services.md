# Web services of the site

Wire changes follow the [compatibility rule](compatibility.md).

Every web service around ITMO.Widgets lives on `widgets.alllexey.dev` under a
path of its own (ITMO.Widgets ADR 0052). Backend is the only source of who the
visitor is and which services they may open: it keeps the registry of the
services and one role per person and service. The reverse proxy (Caddy) asks it
before a request reaches a service; a service gets the answer in headers and
keeps no accounts, no login page and no copy of the roles.

What a role allows inside a service is the service's own business. Backend only
knows the names of the roles.

## Registry

`services`, edited by an admin ([admin routes](admin.md#web-services)):

| Field | Meaning |
|---|---|
| `id` | `[a-z0-9][a-z0-9-]{0,31}`; what the proxy and the service call it |
| `path` | one path segment with a leading slash, unique; not `/api` or `/internal`. By convention `/<id>`, the path the proxy serves |
| `name`, `icon` | the menu entry: 1-60 characters and a `data:image/` URI of at most 8192 characters |
| `visibility` | `public`: everyone; `closed`: only people with a role |
| `roles` | 1 to 10 names, `[a-z][a-z0-9_-]{0,31}`; a role somebody holds cannot be removed (409) |
| `clientId` | the [client app](connections.md#registry) of a closed service, or null |
| secret | `iwsvc_` and 43 base64url characters, shown once; Backend stores the SHA-256 |

A service has at most one role per person, keyed by ISU number: a role may be
granted before the person has an account.

The registry and every role are held in memory, as the client registry is: they
are read again right after a change commits, before the change is answered, and
every minute, so another instance sees a change within a minute. If the read
after a change fails, the old copy is dropped and requests fail until a read
succeeds: a revoked role never keeps working on an old copy.

There is no route that deletes a service. To retire one, make it `closed`,
revoke its roles and remove it from the proxy.

The names of closed services are kept in the database only. They do not appear
in migrations, code, tests or these pages: the repositories are public.

## Who the visitor is

The browser's [`iw_sso` cookie](connections.md#the-sso-cookie), and nothing else.
`iw_client` never leaves `/api`, and an `Authorization` header a visitor sends to
a service decides nothing here.

## What the proxy asks

`GET /internal/authz?service={id}` on every request to a closed service, and on
the requests of a public one that need to know the visitor. The proxy passes
the visitor's headers and `X-Forwarded-Method`, the method of their request.

| Answer | When | The proxy |
|---|---|---|
| 200, `X-IW-User` (ISU number) and `X-IW-Role`, each only when there is one | the visitor may open the service | passes the request on with both headers |
| 404 | no such service, or a closed one the visitor has no role in | answers as the site answers any unknown address |
| 403 `csrf` | the visitor may open it, but the request changes data (any method but `GET`, `HEAD`, `OPTIONS`; a missing `X-Forwarded-Method` counts) and its `Origin` is not the site's (`SITE_ORIGIN`) | returns it |

The two reasons for a 404 are the same to the caller, and it comes before the
403: nobody learns that a closed service exists.

`/internal/**` is for the proxy and the services on the server's own network. The
proxy never routes a visitor's request to it, no visitor's credential is looked
up on it, and it is not in [`openapi.json`](../openapi.json) or the fixtures.

A service receives:

| Header | Value |
|---|---|
| `X-IW-User` | the visitor's ISU number; absent for an anonymous visitor of a public service |
| `X-IW-Role` | their role; absent without one |
| `X-IW-Secret` | the service's secret: the request came through the proxy. A service refuses requests without it |

The proxy removes every incoming `X-IW-*` header first and takes `iw_sso` out of
the `Cookie` header, so a service never sees the visitor's credential.

While Backend is down a closed service answers 502, and so does a request of a
public one that needs to know the visitor. The rest of a public service does not
ask Backend and stays open.

## Who has access

`GET /internal/services/{id}/access` with `X-IW-Secret` is for a service's
background work, which no visitor's request carries. It answers
`ApiResponse<ServiceMember[]>`, by ISU number:

```
ServiceMember {isu: int, role: string}
```

A wrong secret and an unknown service are the same 401 `unauthorized`. A service
that keeps data for a person should stop working for them when they leave this
list.

## Menu

`GET /api/nav`, anonymous or with any credential of the user (the app's bearer,
`iw_client`):

```
SiteNav {user: {isu: int, name: string|null} | null, services: SiteNavService[]}
SiteNavService {id, name, path, icon}
```

`services` are the public ones and the closed ones the caller has a role in, by
name. `path` ends with a slash. A closed service without a role is left out, so
the answer does not tell that it exists. A token of a client's own ITMO session
or of a user who has not enrolled gets the anonymous answer.

## A service's client app

A closed service may name a [client app](connections.md#registry) that connects
people's accounts to it. Then the role decides the connection too:

- Without a role, opening or approving a pairing of that client is 403
  `permission_denied`, with the text of a client that is turned off.
- Revoking the role revokes the person's live connections of that client in the
  same transaction. The phone then ends their ITMO sessions, as after any
  revocation.
- Setting `clientId` revokes nothing: connections made earlier by people without
  a role stay until their owners or an admin end them.

## Storage and privacy

`services`, `service_access` and `sso_sessions` (V48). `service_access` holds an ISU
number, the role, who granted it and when; [account deletion](../ops/account-deletion.md)
removes the person's roles. Every change of the registry and of a role is in the
[admin audit](admin.md#audit). The module logs service ids, never a secret, a cookie
or an ISU number.
