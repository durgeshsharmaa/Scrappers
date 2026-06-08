#!/bin/bash
export PATH=$PATH:/usr/local/go/bin
go mod tidy
go build -o US_Unemployment_Rate_sniper US_Unemployment_Rate_sniper.go
