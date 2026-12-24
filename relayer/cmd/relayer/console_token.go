package main

// relayer console-token: the token of the web console (control.console_token_file).

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

func consoleToken(args []string, out io.Writer) error {
	fl := flag.NewFlagSet("console-token", flag.ContinueOnError)
	fl.SetOutput(out)
	path := fl.String("out", "", "new token file")
	if err := parse(fl, args); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("console-token: -out is needed")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Errorf("console-token: %w", err)
	}
	// never over an existing file: to change the token, remove it first
	f, err := os.OpenFile(*path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("console-token: %w", err)
	}
	// the mode whatever the umask
	_, err = f.WriteString(hex.EncodeToString(raw[:]) + "\n")
	if err = errors.Join(err, f.Chmod(0o600), f.Close()); err != nil {
		os.Remove(*path)
		return fmt.Errorf("console-token: %w", err)
	}
	_, err = fmt.Fprintf(out, "token written to %s (mode 0600); read it from there to sign in to the console\n", *path)
	return err
}
