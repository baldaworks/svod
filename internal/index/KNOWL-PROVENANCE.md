Search policy adapted from Knowl at commit 36f6c8350575001d9ac617d75d3ed9bbd53896e8.

- The lexical package uses pkg/knowl/store/internal/lexical.
- semantic/page.go adapts pkg/knowl/store/internal/hybrid/structured.go to the original fields in a Git OKF page. Repository paths remain Svod identities. Svod does not synthesize Knowl wiki catalog memberships.
- KNOWL-LICENSE preserves the upstream copyright and MIT license.
- semantic/query.go adapts pkg/knowl/store/internal/hybrid/text.go. Native scoring, lexical selection, and fusion in search.go, lexical_search.go, and fusion.go adapt pkg/knowl/store/sqlite/{native_search,search}.go and pkg/knowl/store/internal/hybrid/engine.go.
