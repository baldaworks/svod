# Svod

Svod synchronizes documentation from Git repositories and exposes hybrid search and page reading over MCP. Each source ID is a separate search scope. The Git repository is the source of truth, and the local index can be rebuilt from it.

Svod serves [OKF concept documents](https://github.com/GoogleCloudPlatform/knowledge-catalog/blob/main/okf/SPEC.md), which are UTF-8 Markdown files with YAML frontmatter and a nonempty string `type`. It preserves the original document for reads. Search excludes `index.md`, `log.md`, files outside the configured root, and Markdown without valid OKF frontmatter.

## Build and configure

```bash
go build -o svod ./cmd/svod
```

Save a configuration as `svod.yaml` or point `SVOD_CONFIG` at it. Relative local repository and state paths resolve against the configuration directory.

```yaml
state_dir: .svod
sync_interval: 5m
sync_timeout: 10m
embeddings:
  endpoint: http://127.0.0.1:8080/v1/embeddings
  model: intfloat/multilingual-e5-base
  dimensions: 768
  query_prefix: "query: "
  passage_prefix: "passage: "
sources:
  - id: handbook
    remote: https://example.com/team/handbook.git
    ref: refs/heads/main
    root: docs
```

Set the model, vector dimensions and prefixes to match your embedding provider. Use `api_key_env` for an optional bearer token and `revision` to identify a model revision when the endpoint keeps the same model name. Svod sends passages and queries to the configured embedding endpoint. Choose an endpoint authorized to receive those documents.

A source accepts an HTTPS or SSH repository URL or a local Git repository path. HTTPS token authentication uses the environment variable named by `token_env`. SSH uses the local SSH agent and host verification. The default ref is `refs/heads/main`. Omit `root` to index the entire repository tree. Svod uses an embedded Go Git client.

## Synchronize and connect

```bash
./svod sync handbook
./svod serve stdio
./svod serve http
```

`svod sync <source>` synchronizes one source immediately. It prints the published commit and whether it changed. Both serving modes start synchronization for all sources and retry on the configured interval. The commands share the state directory and coordinate overlapping updates.

For stdio, configure the MCP client to run `svod serve stdio` with the absolute path to the binary and pass `SVOD_CONFIG` in its environment. The legacy `svod serve` command also selects stdio.

For Streamable HTTP, run `svod serve http` and configure the MCP client with `http://127.0.0.1:8090/mcp`. To change the listen address, set `mcp.listen_addr` in `svod.yaml`:

```yaml
mcp:
  listen_addr: "127.0.0.1:9090"
```

The HTTP endpoint has no built-in authentication and grants clients access to every configured source. Use a trusted interface or an authenticating reverse proxy if you expose it beyond loopback.

Until the first successful sync, tools report that the scope is unready.

| MCP tool | Arguments | Result |
| --- | --- | --- |
| `search` | `scope`, `query`, optional `limit` (1–50, default 10) | Paths, titles, snippets, and the indexed Git commit |
| `read_page` | `scope`, `path` | Original OKF Markdown and the indexed Git commit |

A new Git revision rebuilds the lexical and semantic indexes for its scope. Svod publishes both indexes and the pages together. If an update fails, the last successful snapshot remains available for reading. Search requires a successful query embedding and reports provider errors. Source scopes isolate retrieval by ID. The local MCP process grants its client access to all sources in its configuration.

The search projection follows Knowl's lexical tokenization and Markdown passage preparation. SQLite scores cosine similarity using bundled `sqlite-vec`, picks the best passage per page, and returns bounded candidates for reciprocal-rank fusion. The binary supports `CGO_ENABLED=0` with the vector extension built in.

Svod applies embedded Goose migrations to each configured SQLite index before serving and to the selected index before `svod sync <source>`. Migration failures stop the command before it serves requests or fetches Git for that source.

After upgrading, keep the existing `state_dir`. The next sync rebuilds the search projection from Git even when the commit is unchanged. The old publication remains available until a new snapshot commits, and a failed sync can be retried. To roll back the binary after a schema upgrade, restore its matching pre-upgrade state directory or give the old binary a separate state directory so it can rebuild from Git.

## Verify

```bash
go test -race ./...
CGO_ENABLED=0 go test -count=1 ./cmd/svod -run '^TestReleaseWithGitAndMCP$'
git diff --check
```

The release test builds the binary and exercises Git synchronization and both MCP transports using local Git repositories and a test embedding API.
