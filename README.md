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
./svod serve
```

`svod sync <source>` synchronizes one source immediately. It prints the published commit and whether it changed. `svod serve` starts synchronization for all sources and retries them on the configured interval. Both commands use the same state directory and coordinate overlapping updates.

Configure the MCP client to run `svod serve` over stdio. For example, use the absolute path to the binary and pass `SVOD_CONFIG` in the client's environment. Until the first successful sync, tools report that the scope is unready.

| MCP tool | Arguments | Result |
| --- | --- | --- |
| `search` | `scope`, `query`, optional `limit` (1–50, default 10) | Paths, titles, snippets, and the indexed Git commit |
| `read_page` | `scope`, `path` | Original OKF Markdown and the indexed Git commit |

A new Git revision rebuilds the lexical and semantic indexes for its scope. Svod publishes both indexes and the pages together. If an update fails, the last successful snapshot remains available for reading. Search requires a successful query embedding and reports provider errors. Source scopes isolate retrieval by ID. The local MCP process grants its client access to all sources in its configuration.

## Verify

```bash
go test -race ./...
git diff --check
```

The release test builds the binary and exercises Git synchronization and MCP over stdio using local Git repositories and a test embedding API.
