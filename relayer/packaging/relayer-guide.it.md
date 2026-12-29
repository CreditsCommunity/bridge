# Far girare un relayer del bridge USDC accanto al proprio nodo Credits

Il relayer è un secondo programma che gira accanto al nodo e fa funzionare il bridge USDC. È facoltativo. Viene
installato spento e non fa nulla finché non lo si accende. Solo Linux.

**I contratti del bridge non sono ancora definitivi.** Oggi non ci sono indirizzi di contratti da usare. Si può
installare e preparare le chiavi; la cauzione e la candidatura arrivano con una release firmata.

## Cosa serve

- Un nodo Credits fidato con la storia completa (non un nodo "pruned").
- 100.000 CS nel wallet del nodo, **non delegati**, più un po' per le commissioni (cifra del progetto attuale; i
  contratti daranno quella definitiva). Le altre condizioni le mostra il relayer: il wallet del nodo
  deve ricevere almeno 500.000 CS di deleghe di un anno da altri wallet (basta un solo delegante; un voto può chiederne di più).
- Almeno 6 GB di memoria per nodo e relayer insieme.
- POL: almeno 2 POL sull'indirizzo del gas del relayer e pochi centesimi sul proprio wallet Polygon.
- Un wallet Polygon personale (per esempio MetaMask o un hardware wallet). **La sua chiave o frase di recupero
  non va mai messa sul server.**
- Un secondo wallet Credits, non sul server, che riceve indietro la cauzione e le ricompense.
- Un indirizzo HTTPS pubblico per il relayer (con certificato) e un indirizzo a cui gli altri relayer
  raggiungono l'API del nodo.

## 1. Installazione

Installare, e in seguito aggiornare, il relayer solo da un pacchetto del nodo appena scompattato, di cui si è
controllato lo SHA-256, in una cartella in cui solo l'amministratore può scrivere. **Non lanciare mai l'installer
dalla cartella di un nodo che ha già girato:** il nodo esegue codice di contratti scritto da altri, e un nodo
compromesso potrebbe avere modificato lo script, che si esegue da root. Con `PACKAGE` il file del pacchetto
scaricato:

```sh
sudo mkdir /opt/credits-package                       # deve essere nuova: prima rimuovere la vecchia
sudo cp PACKAGE /opt/credits-package/
sudo sha256sum /opt/credits-package/*.tar.gz          # proseguire solo se è lo SHA-256 pubblicato
sudo tar --no-same-owner --no-same-permissions -xzf /opt/credits-package/*.tar.gz -C /opt/credits-package
cd /opt/credits-package/csnode
sudo ./relayer/install-relayer.sh --node-dir <cartella del nodo>
```

`<cartella del nodo>` è la cartella in cui gira il nodo. Se sta sotto una home in cui gli altri non possono
entrare (permessi 0750, quelli predefiniti di Ubuntu), `setup` indica la cartella che blocca e il comando, da eseguire
come proprietario della cartella: `sudo -u <proprietario> setfacl -m u:credits-relayer:x -- <quella cartella>`.
Permette solo all'utente del relayer di attraversarla, non di elencarla né di leggerla; i file al suo interno
leggibili da tutti gli diventano raggiungibili. Se manca `setfacl`, installare il pacchetto `acl`.

Mostra cosa farà e chiede conferma. Chiede anche se copiare la chiave del nodo: al relayer serve. Da quel momento
la chiave è in due punti della stessa macchina. **Non usarla mai in un secondo nodo.**

## 2. Configurazione

```sh
sudo nano /etc/credits-relayer/config.toml
```

- `polygon_wallet`: l'indirizzo (0x...) del proprio wallet Polygon.
- `public_url`: l'indirizzo HTTPS pubblico del relayer; `tls_cert` e `tls_key` se lo serve il relayer stesso.
- La sezione `[contracts]` arriva con la release firmata.
- **Solo fondatori:** `founders`, nella sezione `[relayer]`: i wallet dei nodi di tutti i fondatori concordati, il
  proprio compreso, la stessa lista per ciascuno. Deve esserci prima di avviare il relayer: l'attivazione del bridge
  dipende da questa.

## 3. Configurazione guidata

Con il relayer fermo:

```sh
sudo -u credits-relayer relayer setup -config /etc/credits-relayer/config.toml
```

Controlla la cartella delle chiavi, crea due chiavi nuove (la chiave di **firma** e la chiave del **gas**, che
tiene i POL), mostra i saldi, chiede di firmare un messaggio con il wallet Polygon, poi versa la cauzione e invia
la candidatura. Ogni pagamento viene mostrato prima e parte solo se si scrive `send`. Si può interrompere in
qualsiasi punto e rilanciare: riparte da dove era arrivato e non sostituisce nulla. I messaggi sono in inglese.

Per firmare con MetaMask o un altro wallet, usare la pagina `sign.html` del sito ufficiale dei prelievi (indirizzo
nella release firmata): incollare ciò che `setup` mostra, leggerlo, firmare e incollare la firma nel terminale.
Controllare che il wallet di ritorno mostrato sia il proprio. Va bene anche una firma fatta con un altro strumento.
Nessuno ha mai bisogno della chiave privata o della frase di recupero.

Prima della release firmata si ferma dopo i saldi.

## 4. Copie di sicurezza

**Questi file restano sul server dove sono: al relayer servono.** Farne una copia di sicurezza fuori dal server
(per esempio su una chiavetta USB) ed eliminare solo le copie temporanee fatte nel passaggio:

- `/var/lib/credits-relayer/keys/RelayerSignerPrivate.txt`
- `/var/lib/credits-relayer/keys/RelayerGasPrivate.txt`
- il `NodePrivate.txt` del nodo

Chi ha questi file può agire come il tuo relayer. Per vedere solo gli indirizzi (si possono comunicare):

```sh
sudo -u credits-relayer relayer keys -config /etc/credits-relayer/config.toml
```

## 5. Avvio

```sh
sudo systemctl enable --now credits-relayer
journalctl -u credits-relayer -f
```

## 6. Vedere se si è idonei

```sh
sudo -u credits-relayer relayer ctl status -config /etc/credits-relayer/config.toml
```

Le stesse informazioni si vedono con `relayer-tui` (stesso utente, stesso `-config`) e nella console web, se la si
attiva nella configurazione.

### Prima di votare un candidato

Dopo il lancio si vota anche sui nuovi candidati. Le deleghe di un candidato possono venire da un solo wallet, o da wallet
della stessa persona, anche suoi. Il relayer mostra che cosa potrebbe collegarli:

```sh
sudo -u credits-relayer relayer ctl links -config /etc/credits-relayer/config.toml <id del relayer o wallet>
```

È solo un'informazione: non cambia condizioni né voti, e un legame non è una prova. Se il nodo non ha tutto lo
storico, il comando dice che i legami non sono stati controllati, mai che non ce ne sono.

## 7. Firma della genesi (solo fondatori)

La fanno solo i fondatori concordati, una volta, quando tutti i contratti sono pubblicati. Prima i fondatori si
accordano su indirizzi dei contratti, vault, prezzo e ora di inizio `-t0`. La lista `founders` è già nella
configurazione (passo 2).

1. Avviare il relayer, lasciarlo girare qualche minuto, poi fermarlo: `sudo systemctl stop credits-relayer`.
2. Eseguire `sudo -u credits-relayer relayer genesis-sign -config /etc/credits-relayer/config.toml` con i valori
   concordati (`-token`, `-mint`, `-custody`, `-bonds`, `-exchange`, `-attest`, `-tally`, `-rewards`, `-gov`,
   `-vault`, `-conservative-price`, `-t0`).
3. Confrontare con gli altri fondatori l'hash della genesi mostrato. Solo se coincide, scrivere `sign`. La genesi
   si firma una volta sola e per sempre. Se il comando rifiuta, non aggiungere opzioni per forzarlo senza accordo
   con gli altri.
4. Riavviare il relayer: `sudo systemctl start credits-relayer`.

## Se il server è compromesso

Se qualcun altro è entrato nel server, **la chiave di firma, la chiave del gas e la chiave del nodo sono tutte da
considerare rubate**. Avere due chiavi separate non protegge da questo. Il ladro può agire come il tuo relayer,
spendere i CS e i POL sul server e farti perdere la cauzione firmando un prelievo falso. Senza il tuo wallet
Polygon non può uscire dal gruppo, cambiare il wallet di ritorno, cambiare la chiave di firma, né prendere la
cauzione o le ricompense.

Questi i passi, in ordine. Non riusare il vecchio server. `CONFIG` è `/etc/credits-relayer/config.toml`.

1. **Fermare il relayer** su quel server (`sudo systemctl disable --now credits-relayer`) e scollegare il server
   dalla rete. Questo non toglie le chiavi al ladro. **Avvisare subito gli altri operatori di relayer** sui canali
   della comunità: il software non manda loro alcun messaggio.
2. **Preparare una macchina pulita** con un nodo completo e il relayer. Non avviare nessun nodo con la vecchia
   chiave del nodo. Quando l'installer chiede di copiare la chiave del nodo, rispondere no: quella di questa
   macchina non è la chiave giusta. Dalle copie di sicurezza, rimettere la vecchia chiave del nodo e la vecchia
   chiave di firma (serve finché la nuova non è in vigore), scrivendole come utente del relayer. Per ogni file, con
   `FILE` la copia e `NAME` uguale a `node.key` o `RelayerSignerPrivate.txt`:

   ```sh
   cat FILE | sudo -u credits-relayer sh -c 'umask 077; set -C; cat > /var/lib/credits-relayer/keys/NAME'
   ```

   Ricopiare la configurazione, con nuove
   chiavi API degli RPC, un nuovo certificato TLS e un nuovo token della console.
3. **Creare una nuova chiave del gas e una nuova chiave di firma:**

   ```sh
   sudo -u credits-relayer relayer keygen -out /var/lib/credits-relayer/keys/RelayerGas2Private.txt
   sudo -u credits-relayer relayer keygen -out /var/lib/credits-relayer/keys/RelayerSigner2Private.txt
   ```

   Nella configurazione, puntare `submitter_key_file` al nuovo file del gas. `signer_key_file` resta per ora sul
   vecchio. Fare subito la copia di sicurezza dei due file nuovi. Poi eseguire una volta la configurazione guidata
   (passo 3 di questa guida): prepara ciò che serve a `relayer ctl` e, per chi si è già candidato, non invia nulla.
4. **Registrare la nuova chiave del gas** (solo quando il bridge è attivo e si è membri attivi). Con il relayer
   fermo:

   ```sh
   sudo -u credits-relayer relayer submitter-calldata -config CONFIG
   ```

   Dal proprio computer, inviare con il wallet Polygon la transazione stampata (`to`, `data`, nessun importo). Da
   allora la vecchia chiave del gas non viene più rimborsata dal bridge.
5. **Avviare il relayer e ruotare la chiave di firma:**

   ```sh
   sudo systemctl start credits-relayer
   sudo -u credits-relayer relayer ctl rotate-signer -config CONFIG \
     --new-key /var/lib/credits-relayer/keys/RelayerSigner2Private.txt
   ```

   Mostra il messaggio che il wallet Polygon deve firmare, sul proprio computer. Quando `relayer ctl status` dice
   di riavviare, puntare `signer_key_file` al nuovo file e riavviare. Funziona solo per un membro attivo (o
   inattivo) e a bridge avviato. **Se si è solo candidati, o il bridge non è ancora partito, oggi la chiave di
   firma non si può cambiare così**: chiedere agli altri operatori prima di fare altro.
6. **Spostare i POL rimasti** sul vecchio indirizzo del gas. Il relayer non ha un comando per farlo: importare la
   vecchia chiave del gas dalla copia di sicurezza in un wallet e inviare i POL al nuovo indirizzo. Il ladro
   potrebbe essere più veloce.
7. **La chiave del wallet del nodo non si può cambiare.** La tua partecipazione e la cauzione sono legate a quella.
   Spostare i CS di quel wallet in un wallet sicuro, lasciando solo quanto serve per le commissioni (il ladro può
   fare lo stesso). Per chiudere l'esposizione bisogna uscire (`relayer ctl leave`, con la firma del wallet
   Polygon), ritirare la cauzione dopo 30 giorni (`relayer ctl withdraw-bond`; va al wallet di ritorno) e
   ricominciare con una nuova chiave del nodo.
8. **Dire agli altri operatori cosa si è fatto.** Un prelievo falso firmato con la vecchia chiave può ancora
   costare la cauzione, anche dopo la rotazione. In caso di penalità, fare ricorso entro 30 giorni:
   `relayer ctl appeal <numero> --evidence <file>`.
