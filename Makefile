SHELL := /bin/bash
ROOT := $(shell pwd)
HUB_COMPOSE := infrastructure/hub/compose.yaml
SANDBOX_COMPOSE := sandbox/code-server/compose.yaml
TUNNEL_COMPOSE := infrastructure/hub/compose.tunnel.yaml
DC := docker compose --env-file $(ROOT)/.env

.DEFAULT_GOAL := help

.PHONY: help install up down restart status logs migrate token devices audit-verify health backup restore test sandbox-up sandbox-down sandbox-logs sandbox-isolate tunnel-up tunnel-down

help:
	@grep -E '^[a-z-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN{FS=":.*?## "}{printf "  %-16s %s\n", $$1, $$2}'

install: ## generate .env with fresh secrets if it does not exist
	@if [ -f .env ]; then echo ".env already exists, leaving it alone"; else \
		cp .env.example .env; \
		sed -i "s|^ACP_DB_SUPERUSER_PASSWORD=.*|ACP_DB_SUPERUSER_PASSWORD=$$(openssl rand -hex 24)|" .env; \
		sed -i "s|^ACP_DB_APP_PASSWORD=.*|ACP_DB_APP_PASSWORD=$$(openssl rand -hex 24)|" .env; \
		sed -i "s|^ACP_ADMIN_TOKEN=.*|ACP_ADMIN_TOKEN=$$(openssl rand -hex 32)|" .env; \
		sed -i "s|^SANDBOX_PASSWORD=.*|SANDBOX_PASSWORD=$$(openssl rand -hex 16)|" .env; \
		chmod 600 .env; \
		echo "created .env with generated secrets"; \
	fi

up: ## build and start the hub stack
	$(DC) -f $(HUB_COMPOSE) up -d --build
	@$(MAKE) migrate

down: ## stop the hub stack
	$(DC) -f $(HUB_COMPOSE) down

restart: ## restart the hub stack
	$(DC) -f $(HUB_COMPOSE) restart

status: ## show hub container status
	$(DC) -f $(HUB_COMPOSE) ps

logs: ## follow hub logs
	$(DC) -f $(HUB_COMPOSE) logs -f --tail=100

migrate: ## apply database migrations
	$(DC) -f $(HUB_COMPOSE) exec -T hub alembic upgrade head

token: ## mint a one-time device enrollment token
	@source .env && curl -fsS -X POST http://127.0.0.1:8080/api/v1/enrollment-tokens \
		-H "Authorization: Bearer $$ACP_ADMIN_TOKEN" \
		-H 'Content-Type: application/json' \
		-d '{"labels": {}}' | python3 -m json.tool

devices: ## list enrolled devices
	@source .env && curl -fsS http://127.0.0.1:8080/api/v1/devices \
		-H "Authorization: Bearer $$ACP_ADMIN_TOKEN" | python3 -m json.tool

audit-verify: ## verify the audit log hash chain
	@source .env && curl -fsS http://127.0.0.1:8080/api/v1/audit/verify \
		-H "Authorization: Bearer $$ACP_ADMIN_TOKEN" | python3 -m json.tool

health: ## run the controller health check
	@bash infrastructure/hub/scripts/health-check.sh

backup: ## dump the database to backups/
	@bash infrastructure/hub/scripts/backup.sh

restore: ## restore from a dump: make restore FILE=backups/acp-....sql.gz
	@bash infrastructure/hub/scripts/restore.sh $(FILE)

test: ## run the hub test suite
	$(DC) -f $(HUB_COMPOSE) exec -T hub python -m pytest /srv/hub/tests -q

sandbox-up: ## build and start the jailed agent sandbox
	$(DC) -f $(SANDBOX_COMPOSE) up -d --build

sandbox-down: ## stop the agent sandbox
	$(DC) -f $(SANDBOX_COMPOSE) down

sandbox-logs: ## follow sandbox logs
	$(DC) -f $(SANDBOX_COMPOSE) logs -f --tail=100

sandbox-isolate: ## block the sandbox network from reaching host services
	sudo bash sandbox/isolate-sandbox.sh apply

tunnel-up: ## start the cloudflare tunnel (requires CLOUDFLARE_TUNNEL_TOKEN)
	$(DC) -f $(HUB_COMPOSE) -f $(TUNNEL_COMPOSE) up -d cloudflared

tunnel-down: ## stop the cloudflare tunnel
	$(DC) -f $(HUB_COMPOSE) -f $(TUNNEL_COMPOSE) stop cloudflared
