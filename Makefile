SHELL := /bin/sh
.DEFAULT_GOAL := check

.PHONY: check tidy tidy-check integration
check:
	./scripts/check.sh

tidy:
	go mod tidy

tidy-check:
	go mod tidy -diff

integration:
	python3 integration/run.py
