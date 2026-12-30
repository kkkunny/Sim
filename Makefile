FILE ?= examples/main.sim
SIM = go run ./cmd/sim

.PHONY: lex parse analyze codegen compile run debug fmt fmt-check vet test clean

lex:
	$(SIM) lex $(FILE)

parse:
	$(SIM) parse $(FILE)

analyze:
	$(SIM) analyze $(FILE)

codegen:
	$(SIM) codegen $(FILE)

compile:
	$(SIM) compile $(FILE)

run: compile
	./main.out

debug:
	$(SIM) debug $(FILE)

fmt:
	gofmt -w cmd compiler tests

fmt-check:
	@files=$$(gofmt -l cmd compiler tests); \
	if [ -n "$$files" ]; then \
		echo "unformatted files:"; \
		echo "$$files"; \
		exit 1; \
	fi

vet:
	go vet ./...

test:
	go test ./...

clean:
	rm -f main.out
