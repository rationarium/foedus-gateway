# foedus-gateway

The front door of a Foedus node: sign-in with a GitHub token from the gateway's own GitHub App, a daily preview quota, and the only path to a strict, gapped WeBWorK renderer. A signed-in user posts problem source and gets a short-lived `/p/<id>` link that renders, takes answers and grades. The gateway signs each render as the renderer's integrator; the renderer itself has no public address.

```
foedus-gateway serve                # the HTTP server
foedus-gateway block <login>        # refuse a GitHub account everywhere
foedus-gateway unblock <login>
foedus-gateway token <login>        # mint a gateway token (smoke checks)
foedus-gateway quota <login> <n|default>  # a per-account daily preview limit, 1 to 10000
foedus-gateway users
```

## Configuration

| Variable | Default | |
|---|---|---|
| `GATEWAY_LISTEN` | `:8080` | |
| `PUBLIC_URL` | required | the node's URL; the renderer's `RENDERER_URL` and every token's `aud` |
| `RENDERER_INTERNAL_URL` | `http://renderer:3000` | |
| `PROBLEM_JWT_SECRET` | required | the renderer's `problemJWTsecret` |
| `GITHUB_CLIENT_ID` | | a GitHub App with no permissions and device flow enabled; public. A sign-in is accepted only for a token GitHub reports (`x-oauth-client-id`) was issued to this app |
| `DB_PATH` | `/var/lib/foedus-gateway/gateway.db` | SQLite |
| `LOG_DIR` | `/var/lib/foedus-gateway/logs` | access logs, 14 days |

## Development

```
go vet ./... && go test ./...
```

## License

GPL-3.0-only, as the WeBWorK renderer it fronts. See [LICENSE](LICENSE).
