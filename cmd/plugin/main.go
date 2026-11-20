package main

import (
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
	"github.com/TokenFlux/tr-plugin-welfare/internal/app"
)

func main() { sdk.Serve(app.New()) }
