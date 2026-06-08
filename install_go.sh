#!/bin/bash
# Install Go 1.23.5
wget https://go.dev/dl/go1.23.5.linux-amd64.tar.gz
sudo rm -rf /usr/local/go
sudo tar -C /usr/local -xzf go1.23.5.linux-amd64.tar.gz
# Add to PATH (idempotent-ish)
if ! grep -q "/usr/local/go/bin" ~/.bashrc; then
    echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc
fi
# Immediate Export
export PATH=$PATH:/usr/local/go/bin

# Check version
go version
