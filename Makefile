# The committed contract is generated from the kennembed handlers' wire types.
.PHONY: openapi openapi-check openapi-breaking
openapi:
	go test ./embedserver -run '^TestKennembedOpenAPI$$' -update-openapi

openapi-check:
	go test ./embedserver -run '^TestKennembedOpenAPI$$' -count=1

BASE_REF ?= origin/main
openapi-breaking:
	@set -eu; spec=openapi.json; \
	base=$$(git rev-parse --verify "$(BASE_REF)^{commit}"); \
	if ! git cat-file -e "$$base:$$spec" 2>/dev/null; then \
		echo "First kennembed contract, no baseline at $$base"; exit 0; \
	fi; \
	tmp=$$(mktemp -d); trap 'rm -f "$$tmp/base.json"; rmdir "$$tmp"' EXIT; \
	git show "$$base:$$spec" > "$$tmp/base.json"; \
	go run github.com/oasdiff/oasdiff@v1.31.0 breaking --fail-on ERR "$$tmp/base.json" "$$spec"

.PHONY: check-frontmatter
check-frontmatter:
	@set -eu; \
	base=$$(git rev-parse --verify --end-of-options "$(BASE_REF)^{commit}"); \
	paths=$$(mktemp); trap 'rm -f "$$paths"' EXIT; \
	git diff --no-renames --diff-filter=AMT --name-only -z "$$base" -- '*.md' > "$$paths"; \
	if test -s "$$paths"; then \
		xargs -0 go run go.kenn.io/kit/cmd/kennlint@v0.71.0 frontmatter \
			-changed "$$base" -exclude 'release-notes/**' -- < "$$paths"; \
	fi
