
.PHONY: help go-sync frontend-install frontend-dev frontend-build frontend-lint frontend-test frontend-format frontend-format-check python-install python-test python-lint python-format python-typecheck

help:
	@echo "TOMATO LIVE - Development Commands"
	@echo "go-sync               - Sync Go workspace"
	@echo "frontend-install      - Install frontend dependencies"
	@echo "frontend-dev          - Start frontend development server"
	@echo "frontend-build        - Build frontend"
	@echo "frontend-lint         - Run Oxlint"
	@echo "frontend-test         - Run frontend tests"
	@echo "frontend-format       - Format frontend code"
	@echo "frontend-format-check - Check frontend formatting"
	@echo "python-install        - Install Python dependencies"
	@echo "python-test           - Run Python tests"
	@echo "python-lint           - Run Ruff"
	@echo "python-format         - Format Python code"
	@echo "python-typecheck      - Run Mypy"

go-sync:
	go work sync

frontend-install:
	cd frontend && npm install

frontend-dev:
	cd frontend && npm run dev

frontend-build:
	cd frontend && npm run build

frontend-lint:
	cd frontend && npm run lint

frontend-test:
	cd frontend && npm test

frontend-format:
	cd frontend && npx prettier --write src

frontend-format-check:
	cd frontend && npx prettier --check src

python-install:
	python -m pip install -r services/ai-support/requirements.lock

python-test:
	cd services/ai-support && python -m pytest

python-lint:
	python -m ruff check services/ai-support

python-format:
	python -m ruff format services/ai-support

python-typecheck:
	python -m mypy services/ai-support
