# Relayer

The USDC bridge relayer: a separate Go process that runs next to a Credits node.
Plan: `docs/superpowers/plans/2026-12-11-relayer.md`. Spec: `docs/spec.md`.

Go module `github.com/CreditsCommunity/bridge/relayer`, Go 1.22.

## Build

| Target | What it does |
| --- | --- |
| `make gen` | Fetches the Thrift IDL and generates the Go stubs (below). |
| `make test` | `go vet ./...` and `go test ./...`. |
| `make build` | Static binary into `bin/` (`CGO_ENABLED=0 -trimpath -buildvcs=false`). |
| `make vectors` | Regenerates test vectors (no generators yet). |

CI (`.github/workflows/relayer.yml`) runs `make -C relayer gen test`.

## Thrift generation

The Go stubs in `internal/credits/gen/{api,general,apidiag}` are generated at
build time and never committed (git-ignored). `make gen` needs the `thrift`
compiler **0.19.0** on `PATH` (it fails on any other version; Ubuntu 24.04
ships it as `thrift-compiler`) and network access to GitHub.

`scripts/fetch-idl.sh` fetches `CreditsCommunity/thrift-interface-definitions`
at commit `0b6e6d0d357af8c38ea39256593bfee73187846c` into `.idl/` (git-ignored)
and fails if the checked-out commit differs.

IDL patches: none. (If the Go generator ever rejects an IDL identifier, the
script renames it in the `.idl/` copy only, which keeps the wire format because
binary encoding uses field ids; the rename is listed here.)

## Dependencies

`go.mod` pins every library of the plan's Tech Stack. `internal/deps/deps.go`
holds blank imports of them so that tasks developed in parallel never edit
`go.mod`; it is removed when the real imports exist (Task 33).

<!-- Later tasks add their sections below (configuration, keys, operation, claim page, e2e). -->

## Amounts and periods

`internal/units` holds csUSDC (`CsUSDC`, also `Price`) and CS (`CS`) as integers in units of 10^-6; decimals are
parsed by hand, with no float and no exponent, and printed with 6 decimals. The node's `Amount` can carry up to
18 decimals: `CSFromAmount` and `CS.WholeCS` round towards minus infinity. `internal/period` derives hour, day,
epoch and slot from block times in milliseconds; epochs are 7 days (168 slots) from the genesis `t0`, and the
epoch is 0 before `t0`, as in the contracts. Values that do not fit panic instead of wrapping.

## Configuration

One TOML file; `config.example.toml` lists every key with its default. An
unknown key is an error. `registry`, `bonds`, `polygon_wallet`, the node and
Polygon key files and the directories are required; the other eight contract
keys and `vault` stay empty until they are deployed. All key files must be
inside `keys.dir`, which must be outside the node's data directory and outside
the published directories. `polygon_wallet` must differ from the signing key's
address.

## Certificates

`internal/cert` is the catalogue of the 21 certificates: their canonical `relay` texts, payloads, keys, struct
hashes and digests, thresholds and targets, checked against `contracts/credits/src/lib/Cert.java`,
`testvectors/certs.json` and the `signerset-*` vectors of `testvectors/eip712.json`. A `Fact` comes from a
builder or from `Parse` (for a peer's file or a node's answer); both refuse what is not canonical, and the methods
of a `Fact` panic on one made any other way.

`Participation` keeps the entry order of the source contract (the members of its copy first); the other payload
lists are sorted by the builder. `Targets` is empty for a flag pair or participation source that no contract takes.

