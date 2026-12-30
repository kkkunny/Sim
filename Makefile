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
	gofmt -w .

fmt-check:
	@out=$$(gofmt -l . 2>&1); \
	status=$$?; \
	if [ $$status -ne 0 ]; then \
		echo "$$out"; \
		exit $$status; \
	fi; \
	if [ -n "$$out" ]; then \
		echo "unformatted files:"; \
		echo "$$out"; \
		exit 1; \
	fi

vet:
	go vet ./...

test:
	go test ./...

clean:
	rm -f main.out
