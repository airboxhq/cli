#!/bin/sh
# Shell completions for the archives and the Homebrew cask, made by the CLI itself before a release.
set -e
rm -rf completions
mkdir completions
for shell in bash zsh fish; do
	go run ./cmd/airbox completion "$shell" > "completions/airbox.$shell"
done
