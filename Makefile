all:: lint test build

DOCS_IMAGE_VERSION="v1.14.2"

.PHONY: lint
lint:
	@echo ">> running golangci-lint"
	golangci-lint run ./...

.PHONY: test
test:
	@echo ">> running all tests"
	GO111MODULE=on go test -race  ./...

.PHONY: e2e
e2e:
	@echo ">> running the e2e tests against a fake GitHub API"
	go test -count=1 -v ./e2e/...

.PHONY: e2e-real-runner
e2e-real-runner:
	@echo ">> running the e2e test with a real self-hosted runner"
	./e2e/real-runner.sh

.PHONY: build
build:
	go build -o github-actions-exporter .

.PHONY: docs
docs:
	@docker run \
	--rm \
	--workdir=/helm-docs \
	--volume "$$(pwd):/helm-docs" \
	-u $$(id -u) \
	jnorwood/helm-docs:$(DOCS_IMAGE_VERSION) \
	helm-docs -c ./charts/$* -t ./README.md.gotmpl -o ./README.md
