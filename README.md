# foedus-gateway

The front door of a Foedus node: GitHub sign-in, a daily preview quota, and the only path to a strict, gapped WeBWorK renderer. A signed-in user posts problem source and gets a short-lived `/p/<id>` link that renders, takes answers and grades. The gateway signs each render as the renderer's integrator; the renderer itself has no public address.

```
foedus-gateway serve                # the HTTP server
foedus-gateway block <login>        # refuse a GitHub account everywhere
foedus-gateway unblock <login>
foedus-gateway token <login>        # mint a gateway token (smoke checks)
foedus-gateway users
```

## Configuration

| Variable | Default | |
|---|---|---|
| `GATEWAY_LISTEN` | `:8080` | |
| `PUBLIC_URL` | required | the node's URL; the renderer's `RENDERER_URL` and every token's `aud` |
| `RENDERER_INTERNAL_URL` | `http://renderer:3000` | |
| `PROBLEM_JWT_SECRET` | required | the renderer's `problemJWTsecret` |
| `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` | | the GitHub OAuth App (device flow enabled) |
| `SESSION_KEY` | required | signs session cookies |
| `DB_PATH` | `/var/lib/foedus-gateway/gateway.db` | SQLite |
| `LOG_DIR` | `/var/lib/foedus-gateway/logs` | access logs, 14 days |

## Development

```
go vet ./... && go test ./...
```

## License

GPL-3.0-only, as the WeBWorK renderer it fronts. See [LICENSE](LICENSE).
