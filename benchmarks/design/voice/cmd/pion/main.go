package main

import (
	"fmt"

	"github.com/pion/webrtc/v4"
)

// Never connects: it only proves the package links without cgo.
func main() {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	fmt.Println(pc != nil, err)
}
