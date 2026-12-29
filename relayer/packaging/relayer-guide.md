# Running a USDC bridge relayer beside your Credits node

A relayer is a second program that runs next to your node and helps the USDC bridge. It is optional. It is
installed off and does nothing until you turn it on. Linux only.

**The bridge contracts are not final yet.** There are no contract addresses to use today. You can install and
prepare the keys now; the bond and the application come with a signed release.

## What you need

- A trusted Credits node with the full history (not a pruned one).
- 100,000 CS in the node's wallet that are **not delegated**, plus a little for fees (the current design; the
  contracts give the final figure). Other conditions are shown by the relayer: the node's wallet needs at
  least 500,000 CS of one-year delegations from other wallets (one donor is enough; a vote can ask for more).
- At least 6 GB of memory for the node and the relayer together.
- POL: at least 2 POL on the relayer's gas address, and a few cents on your own Polygon wallet.
- Your own Polygon wallet (for example MetaMask or a hardware wallet). **Never put its key or recovery phrase
  on the server.**
- A second Credits wallet, not on the server, that receives the bond back and your rewards.
- A public HTTPS address for your relayer (certificate included), and an address where other relayers can reach
  your node's API.

## 1. Install

Install, and later update, the relayer only from a freshly unpacked node package whose SHA-256 you checked, in a
folder that only the administrator can write. **Never run the installer from the folder of a node that has been
running:** the node runs other people's contract code, and a compromised node could have changed the script, which
you run as root. With `PACKAGE` the package file you downloaded:

```sh
sudo mkdir /opt/credits-package                       # must be new: remove the old one first
sudo cp PACKAGE /opt/credits-package/
sudo sha256sum /opt/credits-package/*.tar.gz          # go on only if it is the published SHA-256
sudo tar --no-same-owner --no-same-permissions -xzf /opt/credits-package/*.tar.gz -C /opt/credits-package
cd /opt/credits-package/csnode
sudo ./relayer/install-relayer.sh --node-dir <node folder>
```

`<node folder>` is the folder your node runs in. If it is under a home directory that others cannot enter (mode
0750, Ubuntu's default), `setup` names the folder that blocks and the command, run as the folder's owner:
`sudo -u <owner> setfacl -m u:credits-relayer:x -- <that folder>`. It lets the relayer's user alone pass through, not
list or read; files inside that are readable by all become reachable to it. If `setfacl` is missing, install the
`acl` package.

It shows what it will do and asks. It also asks whether to copy your node's key: the relayer needs it. From
then on the key is in two places on this machine. **Never run that key in a second node.**

## 2. Fill in the configuration

```sh
sudo nano /etc/credits-relayer/config.toml
```

- `polygon_wallet`: the address (0x...) of your own Polygon wallet.
- `public_url`: your relayer's public HTTPS address; `tls_cert` and `tls_key` if the relayer serves it itself.
- The `[contracts]` section comes with the signed release.
- **Founders only:** `founders`, in the `[relayer]` section: the node wallets of all the agreed founders, yours
  included, the same list at every founder. It must be there before the relayer starts: the activation of the bridge
  depends on it.

## 3. Guided set-up

With the relayer stopped:

```sh
sudo -u credits-relayer relayer setup -config /etc/credits-relayer/config.toml
```

It checks the key folder, makes two new keys (the **signer** key, which signs, and the **gas** key, which holds
POL), shows the balances, asks you to sign a message with your Polygon wallet, and then pays the bond and applies.
Every payment is shown first and is sent only if you type `send`. You can stop at any point and run it again: it
goes on from where it was and replaces nothing.

To sign with MetaMask or another wallet, use the page `sign.html` of the official claim site (address in the
signed release): paste what `setup` shows, read it, sign, and paste the signature back. Check that the CS return
wallet it shows is yours. A signature made with another tool works too. Nobody ever needs your private key or
recovery phrase.

Before the signed release it stops after the balances.

## 4. Back up

**Keep these files on the server where they are: the relayer needs them.** Make one backup of them away from the
server (for example on a USB stick), and delete only the temporary copies you made on the way:

- `/var/lib/credits-relayer/keys/RelayerSignerPrivate.txt`
- `/var/lib/credits-relayer/keys/RelayerGasPrivate.txt`
- your node's `NodePrivate.txt`

Whoever has these files can act as your relayer. To see only the addresses (safe to share):

```sh
sudo -u credits-relayer relayer keys -config /etc/credits-relayer/config.toml
```

## 5. Start

```sh
sudo systemctl enable --now credits-relayer
journalctl -u credits-relayer -f
```

## 6. See whether you are eligible

```sh
sudo -u credits-relayer relayer ctl status -config /etc/credits-relayer/config.toml
```

The same is shown by `relayer-tui` (same user, same `-config`) and by the web console, if you turn it on in the
configuration.

### Before you vote on an applicant

After the launch you also vote on new applicants. The delegations of an applicant may come from one wallet, or from
wallets of one holder, its own included. The relayer shows what may link them:

```sh
sudo -u credits-relayer relayer ctl links -config /etc/credits-relayer/config.toml <relayer id or wallet>
```

It is information only: it changes no condition and no vote, and a link is not a proof. If your node does not have the
whole history, it says that the links were not checked, never that there are none.

## 7. Genesis signature (founders only)

Only the agreed founders do this, once, when the whole set of contracts is published. All founders agree first on
the contract addresses, the vault, the price and the start time `-t0`. The `founders` list is already in the
configuration (step 2).

1. Start the relayer once and let it run for a few minutes, then stop it: `sudo systemctl stop credits-relayer`.
2. Run `sudo -u credits-relayer relayer genesis-sign -config /etc/credits-relayer/config.toml` with the values the
   founders agreed (`-token`, `-mint`, `-custody`, `-bonds`, `-exchange`, `-attest`, `-tally`, `-rewards`, `-gov`,
   `-vault`, `-conservative-price`, `-t0`).
3. Compare the genesis hash it shows with the other founders. Only if it is the same, type `sign`. A genesis is
   signed once and for ever. If it refuses, do not add override options without agreeing with the others.
4. Start the relayer again: `sudo systemctl start credits-relayer`.

## If the server is compromised

If somebody else got into the server, treat **the signer key, the gas key and the node key as stolen**. Having two
separate keys does not protect against this. The thief can act as your relayer, spend the CS and POL on the
server, and make you lose the bond by signing a false claim. Without your Polygon wallet the thief cannot leave,
change your return wallet, change your signer key, or take the bond or the rewards.

Do these in order. Do not reuse the old server. `CONFIG` below is `/etc/credits-relayer/config.toml`.

1. **Stop the relayer** on that server (`sudo systemctl disable --now credits-relayer`) and take the server off
   the network. This does not take the keys back from the thief. **Tell the other relayer operators now**, in the
   community channels: the software sends them no message.
2. **Prepare a clean machine** with a full node and the relayer. Do not start any node with the old node key.
   When the installer asks to copy the node key, answer no: the key of this machine's node is not the one. From your
   backups, restore the old node key and the old signer key (you need it until the new one is in force), writing them
   as the relayer's user. For each file, with `FILE` the backup and `NAME` `node.key` or
   `RelayerSignerPrivate.txt`:

   ```sh
   cat FILE | sudo -u credits-relayer sh -c 'umask 077; set -C; cat > /var/lib/credits-relayer/keys/NAME'
   ```

   Copy your configuration, with new RPC API keys, a new TLS
   certificate and a new console token.
3. **Make a new gas key and a new signer key:**

   ```sh
   sudo -u credits-relayer relayer keygen -out /var/lib/credits-relayer/keys/RelayerGas2Private.txt
   sudo -u credits-relayer relayer keygen -out /var/lib/credits-relayer/keys/RelayerSigner2Private.txt
   ```

   In the configuration, set `submitter_key_file` to the new gas file. Leave `signer_key_file` on the old one for
   now. Back up the two new files. Then run the guided set-up once (step 3 of this guide): it prepares what
   `relayer ctl` needs, and for a member that has already applied it sends nothing.
4. **Register the new gas key** (only once the bridge is running and you are an active member). With the relayer
   stopped:

   ```sh
   sudo -u credits-relayer relayer submitter-calldata -config CONFIG
   ```

   From your own computer, send the transaction it prints (`to`, `data`, no value) with your Polygon wallet. The
   old gas key is then no longer refunded by the bridge.
5. **Start the relayer and rotate the signer key:**

   ```sh
   sudo systemctl start credits-relayer
   sudo -u credits-relayer relayer ctl rotate-signer -config CONFIG \
     --new-key /var/lib/credits-relayer/keys/RelayerSigner2Private.txt
   ```

   It shows the message your Polygon wallet must sign, on your own computer. When `relayer ctl status` says to
   restart now, set `signer_key_file` to the new file and restart. This works only for an active (or inactive)
   member and after the bridge has started. **If you have only applied, or the bridge has not started yet, the
   signer key cannot be changed this way today**: ask the other operators before doing anything else.
6. **Move the POL left** on the old gas address. The relayer has no command for this: import the old gas key from
   your backup into a wallet and send the POL to the new gas address. The thief may be faster.
7. **The node wallet's key cannot be changed.** Your membership and your bond are tied to it. Move the CS in that
   wallet to a safe wallet, keeping only what the fees need (the thief can do the same). To end the exposure you
   must leave (`relayer ctl leave`, signed with your Polygon wallet), withdraw the bond after 30 days
   (`relayer ctl withdraw-bond`; it goes to your return wallet) and start again with a new node key.
8. **Tell the other operators what you have done.** A false claim signed with the old key can still cost the bond,
   even after the rotation. If you are slashed, appeal within 30 days:
   `relayer ctl appeal <number> --evidence <file>`.
