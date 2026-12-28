package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/peer"
)

const (
	authorityName = "ca"
	authorityDays = 3650
	serverDays    = 825
	maxDays       = 36500
)

// clusterCmd handles the cluster command.
func clusterCmd(args []string) int {
	if len(args) == 0 {
		return showHelp(printClusterUsage)
	}
	var run func(args []string) (string, error)
	switch args[0] {
	case "init-ca":
		run = initAuthority
	case "issue-cert":
		run = issueCertificate
	case "-h", "--help", "help":
		return showHelp(printClusterUsage)
	default:
		fmt.Fprintf(os.Stderr, "Unknown cluster subcommand: %s\n", args[0])
		fmt.Fprintln(os.Stderr, "Run 'oba cluster help' for usage.")
		return 1
	}
	message, err := run(args[1:])
	switch {
	case errors.Is(err, flag.ErrHelp):
		return 0 // The flag package has printed the options.
	case err != nil:
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	fmt.Println(message)
	return 0
}

// initAuthority creates the authority of a new cluster. A second authority in the
// same place would make the certificates of all servers worthless.
func initAuthority(args []string) (string, error) {
	fs := flag.NewFlagSet("cluster init-ca", flag.ContinueOnError)
	out := fs.String("out", ".", "Directory for ca.crt and ca.key")
	days := fs.Int("days", authorityDays, "Days until the authority expires")
	validity, err := parseValidity(fs, args, days)
	if err != nil {
		return "", err
	}
	certFile, keyFile := pairFiles(*out, authorityName)
	for _, file := range []string{certFile, keyFile} {
		if _, err := os.Lstat(file); !errors.Is(err, os.ErrNotExist) {
			return "", errors.Join(fmt.Errorf("%s exists: the servers of its cluster trust only this authority", file), err)
		}
	}
	authority, err := peer.NewAuthority(validity)
	if err != nil {
		return "", err
	}
	if err := writePair(*out, authorityName, authority); err != nil {
		return "", err
	}
	return fmt.Sprintf("Created %s and %s", certFile, keyFile), nil
}

// issueCertificate creates the certificate of a server. A running server uses the
// new files without a restart.
func issueCertificate(args []string) (string, error) {
	fs := flag.NewFlagSet("cluster issue-cert", flag.ContinueOnError)
	ca := fs.String("ca", ".", "Directory with ca.crt and ca.key")
	node := fs.Uint64("node", 0, "ID of the server, a positive number (required)")
	out := fs.String("out", ".", "Directory for node-<ID>.crt and node-<ID>.key")
	days := fs.Int("days", serverDays, "Days until the certificate expires")
	validity, err := parseValidity(fs, args, days)
	if err != nil {
		return "", err
	}
	if *node == 0 {
		return "", errors.New("-node is required: the ID of the server, a positive number")
	}
	var authority peer.KeyPair
	certFile, keyFile := pairFiles(*ca, authorityName)
	if authority.Cert, err = os.ReadFile(certFile); err != nil {
		return "", err
	}
	if authority.Key, err = os.ReadFile(keyFile); err != nil {
		return "", err
	}
	pair, err := authority.Issue(*node, validity)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("node-%d", *node)
	if err := writePair(*out, name, pair); err != nil {
		return "", err
	}
	certFile, keyFile = pairFiles(*out, name)
	return fmt.Sprintf("Created %s and %s", certFile, keyFile), nil
}

func parseValidity(fs *flag.FlagSet, args []string, days *int) (time.Duration, error) {
	if err := fs.Parse(args); err != nil {
		return 0, err
	}
	if fs.NArg() > 0 {
		return 0, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if *days < 1 || *days > maxDays {
		return 0, fmt.Errorf("-days must be from 1 to %d", maxDays)
	}
	return time.Duration(*days) * 24 * time.Hour, nil
}

func pairFiles(dir, name string) (cert, key string) {
	return filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
}

// writePair writes both files, or none when one of them cannot be written.
func writePair(dir, name string, pair peer.KeyPair) error {
	if err := fsutil.MkdirAll(dir); err != nil {
		return err
	}
	certFile, keyFile := pairFiles(dir, name)
	key, err := fsutil.Stage(keyFile)
	if err != nil {
		return err
	}
	cert, err := fsutil.Stage(certFile)
	if err != nil {
		return errors.Join(err, key.Discard())
	}
	_, keyErr := key.Write(pair.Key)
	_, certErr := cert.Write(pair.Cert)
	if err := errors.Join(keyErr, certErr); err != nil {
		return errors.Join(err, fsutil.Discard(key, cert))
	}
	return fsutil.Commit(key, cert)
}
