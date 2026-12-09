# Credits USDC bridge

A bridge that carries native USDC from Polygon PoS to the Credits network as **csUSDC** ("Credits
Bridged USDC", 1 to 1) and back, with a CS ↔ csUSDC order book on Credits. No single key or server
controls it: independent relayers, each a Credits full node, must agree before anything is minted
or paid.

**Status: design, prototype in progress.** The specification is complete and reviewed (revision 7
moved the bridge from BSC + USDT to Polygon PoS + USDC, decision D23: BNB and USDT are not available
to EU retail users under MiCA). The phase 2 implementation plans are in
[docs/superpowers/plans/](docs/superpowers/plans/); the prototype is being written on a development
branch. Nothing here is deployed on any mainnet.

| What | Where |
|---|---|
| Specification (start with the glossary, §0, and the worked scenarios, §16) | [docs/spec.md](docs/spec.md) |
| Slides: how it works, how to become a relayer, two scenarios | [docs/slides/](docs/slides/) (open `index.html`) |
| Security reviews of the design | [docs/reviews/](docs/reviews/) |
| Runtime probes: what the design needs from the Credits executor, a private Credits network and the EVM side (measured on BSC before D23) | [probes/](probes/), CI in [.github/workflows/probes.yml](.github/workflows/probes.yml) |

The Credits node, contract executor and wallet live in the other repositories of
[CreditsCommunity](https://github.com/CreditsCommunity).
