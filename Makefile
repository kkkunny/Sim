FILE ?= examples/main.sim
SIM = go run ./cmd/sim

.PHONY: lex parse analyze codegen compile run debug test clean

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

test:
	go test ./...

clean:
	rm -f main.out
