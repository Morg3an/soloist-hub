//go:build ignore

// Scrub turns `soloist ctl trace` output into a fixture without personal data:
//
//	soloist ctl trace > /tmp/trace.raw   # play, skip, pause… then Ctrl-C
//	go run internal/upstream/fixtures/scrub.go < /tmp/trace.raw > internal/upstream/fixtures/NAME.jsonl
//
// Device names, Spotify URIs/uids, entity names and cover URLs are replaced by stable
// placeholders (same input → same placeholder). Review the output before committing.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
)

var seen = map[string]string{}

func placeholder(kind, v string) string {
	if p, ok := seen[kind+v]; ok {
		return p
	}
	n := len(seen) + 1
	p := map[string]string{
		"name": fmt.Sprintf("Name %d", n),
		"url":  fmt.Sprintf("https://i.scdn.co/image/fixture%d", n),
	}[kind]
	if kind == "uri" { // spotify:<type>:<id> → spotify:<type>:fixture<n>
		parts := strings.SplitN(v, ":", 3)
		p = fmt.Sprintf("%s:%s:fixture%d", parts[0], parts[1], n)
	}
	seen[kind+v] = p
	return p
}

func scrub(v any) any {
	switch t := v.(type) {
	case []any:
		for i := range t {
			t[i] = scrub(t[i])
		}
	case map[string]any:
		for k, val := range t {
			s, isStr := val.(string)
			switch {
			case k == "device_name" && isStr:
				t[k] = "Test Speaker"
			case (k == "uri" || k == "uid") && isStr && strings.Count(s, ":") >= 2:
				t[k] = placeholder("uri", s)
			case k == "name" && isStr:
				t[k] = placeholder("name", s)
			case k == "url" && isStr:
				t[k] = placeholder("url", s)
			default:
				t[k] = scrub(val)
			}
		}
	}
	return v
}

func main() {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		i := bytes.IndexByte(line, '{')
		if i < 0 {
			continue // "connected to …" banner
		}
		dec := json.NewDecoder(bytes.NewReader(line[i:]))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			log.Fatalf("bad frame: %v", err)
		}
		out, err := json.Marshal(scrub(v))
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(string(out))
	}
	if err := sc.Err(); err != nil {
		log.Fatal(err)
	}
}
