COMPOSE ?= docker compose
SERVICE ?= dev

.PHONY: build tidy test run probe picprog web web-bg web-logs shell down

build:
	$(COMPOSE) run --rm --build $(SERVICE) go build -o bin/pop-com ./cmd/pop-com

tidy:
	$(COMPOSE) run --rm $(SERVICE) go mod tidy

test:
	$(COMPOSE) run --rm $(SERVICE) go test ./...

run:
	$(COMPOSE) run --rm $(SERVICE) go run ./cmd/pop-com

probe:
	$(COMPOSE) run --rm $(SERVICE) go run ./cmd/probe

# Пример: make picprog ARGS="info"
#         make picprog ARGS="flash -hex programmer/firmware/FW159.hex -backup backup.hex"
picprog:
	$(COMPOSE) run --rm prog $(ARGS)

web:
	$(COMPOSE) up --build web

web-bg:
	$(COMPOSE) up --build -d web

web-logs:
	$(COMPOSE) logs -f web

shell:
	$(COMPOSE) run --rm $(SERVICE) bash

down:
	$(COMPOSE) down
