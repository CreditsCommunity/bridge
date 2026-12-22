// Package deps holds blank imports of every library of the Tech Stack at the
// version pinned in go.mod, so that parallel tasks never edit go.mod.
// Task 33 removes this file once the real imports exist.
package deps

import (
	_ "github.com/BurntSushi/toml"
	_ "github.com/apache/thrift/lib/go/thrift"
	_ "github.com/ethereum/go-ethereum/common"
	_ "github.com/ethereum/go-ethereum/crypto"
	_ "github.com/ethereum/go-ethereum/ethclient"
	_ "github.com/mr-tron/base58"
	_ "go.etcd.io/bbolt"
	_ "golang.org/x/sys/unix"
)
