// Command probe prints what Audiograft reads from a file (used to compare the Go reader with the Python one).
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/flipou83/audiograft/internal/media"
)

func main() {
	o := media.DefaultOptions
	o.MediaInfo = false
	var all []any
	for _, p := range os.Args[1:] {
		i, err := media.Probe(p, o)
		if err != nil {
			all = append(all, map[string]string{"error": err.Error()})
			continue
		}
		all = append(all, i)
	}
	b, _ := json.MarshalIndent(all, "", " ")
	fmt.Println(string(b))
}
