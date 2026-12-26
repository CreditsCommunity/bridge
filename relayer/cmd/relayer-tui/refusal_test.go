package main

import "github.com/CreditsCommunity/bridge/relayer/internal/contracts"

var contractRefusal = contracts.CallError{Message: "too soon", Prefix: "soon"}
