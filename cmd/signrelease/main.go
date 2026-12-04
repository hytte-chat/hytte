// Command signrelease generates an Ed25519 release signing keypair (-keygen)
// or signs a release artifact (checksums.txt -> checksums.txt.sig) using
// HYTTE_RELEASE_SIGNING_KEY (64-char hex Ed25519 seed) for HYT-03.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"
)

func main() {
	keygen := flag.Bool("keygen", false, "generate a new Ed25519 release signing keypair")
	flag.Parse()

	if *keygen {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("HYTTE_RELEASE_SIGNING_KEY (GitHub Actions secret):\n%s\n\n", hex.EncodeToString(priv.Seed()))
		fmt.Printf("HYTTE_RELEASE_PUBKEY (embed in binary / GitHub Actions var):\n%s\n", hex.EncodeToString(pub))
		return
	}

	if flag.NArg() != 2 {
		log.Fatalf("usage: signrelease <artifact> <signature-out>  |  signrelease -keygen")
	}
	seedHex := strings.TrimSpace(os.Getenv("HYTTE_RELEASE_SIGNING_KEY"))
	seed, err := hex.DecodeString(seedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		log.Fatal("HYTTE_RELEASE_SIGNING_KEY must be a 64-character hex Ed25519 seed")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	data, err := os.ReadFile(flag.Arg(0))
	if err != nil {
		log.Fatalf("reading %s: %v", flag.Arg(0), err)
	}
	sig := ed25519.Sign(priv, data)
	if err := os.WriteFile(flag.Arg(1), []byte(base64.StdEncoding.EncodeToString(sig)+"\n"), 0o644); err != nil {
		log.Fatalf("writing %s: %v", flag.Arg(1), err)
	}
}
