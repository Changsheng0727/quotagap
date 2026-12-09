.PHONY: test lint demo oracle

RUN = go run .

test:
	test -z "$$(gofmt -l *.go tests)"
	go vet ./...
	go test -race -count=1 ./...

# The repository root is the plugin, so the plugin has the Go source and
# vendored parser it builds from. Not --strict: the only warning is that the
# contributors' CLAUDE.md at the root isn't loaded as plugin context, which is
# intended.
lint:
	claude plugin validate .

# Checks the predictions against a real kube-apiserver (downloads the envtest
# binaries; needs curl, openssl and network access).
oracle:
	sh scripts/oracle.sh

# shop and atlantis have findings, so -fail exits 1 there. healthy and podinfo
# must stay quiet under -fail. A cut file must be refused with exit 3.
demo:
	$(RUN) examples/shop
	sh scripts/run.sh -fail examples/shop > /dev/null || test $$? -eq 1
	sh scripts/run.sh -fail examples/atlantis > /dev/null || test $$? -eq 1
	$(RUN) -fail examples/healthy
	$(RUN) -fail examples/podinfo
	$(RUN) -used running examples/healthy/app.yaml examples/live/shop-live.yaml
	sh scripts/run.sh -fail examples/testdata/cut examples/shop/policy.yaml > /dev/null || test $$? -eq 3
