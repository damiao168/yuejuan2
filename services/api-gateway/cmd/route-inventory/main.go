package main

import (
	"fmt"
	"os"

	"edugrade-enterprise/services/api-gateway/internal/apicontract"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: route-inventory <repository root> <gateway source directory>")
		os.Exit(2)
	}
	if err := apicontract.WriteRouteInventory(os.Stdout, os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
