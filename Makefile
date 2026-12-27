FILE ?= examples/main.sim

.PHONY: lex parse analyze codegen compile run debug test clean

lex:
	go run -tags lex . $(FILE)

parse:
	go run -tags parse . $(FILE)

analyze:
	go run -tags analyze . $(FILE)

codegen:
	go run -tags codegen . $(FILE)

compile:
	go run -tags compile . $(FILE)

run: compile
	./main.out

debug:
	go run -tags debug . $(FILE)

test:
	go test ./...

clean:
	rm -f main.out
