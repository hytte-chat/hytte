// Package tunnel exposes the local server on a public HTTPS URL without any
// port forwarding or account:
//
//   - Cloudflare quick tunnel, when the cloudflared binary is installed (fast).
//   - localhost.run over SSH otherwise (built in, but throttled on the free tier).
package tunnel

import (
	"log"
	"os/exec"
)

// CloudflaredDownloadURL is where users can get the cloudflared binary.
const CloudflaredDownloadURL = "https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/"

// Run keeps a tunnel to localIP:localPort open for the life of the process,
// reconnecting when it drops. onURL is called with each new public URL (free
// tunnels get a new URL on every connect). useTLS means the local server
// speaks HTTPS; its certificate is not verified, so a self-signed one works.
// It only returns on a fatal error.
func Run(localIP string, localPort int, useTLS bool, knownHostsFile string, onURL func(string)) error {
	if localIP == "" || localIP == "0.0.0.0" || localIP == "::" {
		localIP = "127.0.0.1"
	}
	if bin, err := exec.LookPath("cloudflared"); err == nil {
		log.Printf("tunnel: using Cloudflare quick tunnel (%s)", bin)
		return runCloudflared(bin, localIP, localPort, useTLS, onURL)
	}
	log.Printf("tunnel: cloudflared not found — falling back to localhost.run, which is free but slow (first page load can take a minute).")
	log.Printf("tunnel: for a fast tunnel, install cloudflared: %s", CloudflaredDownloadURL)
	return runLocalhostRun(localIP, localPort, useTLS, knownHostsFile, onURL)
}
