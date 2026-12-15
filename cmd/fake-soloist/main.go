// Command fake-soloist serves a recorded, scrubbed Soloist session on a random loopback
// port, for working on the dashboard without Spotify: `make fake-soloist`, then
// `soloist-hub serve -ws <printed address>`. Commands are acknowledged but change nothing.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"soloist-hub/internal/upstream/fakesoloist"
)

func main() {
	fixture := flag.String("fixture", "internal/upstream/fixtures/playback.jsonl", "recorded session (JSON lines)")
	flag.Parse()
	data, err := os.ReadFile(*fixture)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	first := map[string][]byte{} // the first frame of each type
	for line := range bytes.Lines(data) {
		var f struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(line, &f) == nil && first[f.Type] == nil {
			first[f.Type] = bytes.TrimSpace(line)
		}
	}
	s := fakesoloist.New(first["auth_state"], first["playback_state"], first["queue_changed"])
	defer s.Close()
	fmt.Printf("fake Soloist on %s; run: soloist-hub serve -ws %s\n", s.Addr, s.Addr)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	<-stop
}
