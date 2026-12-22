package main

import (
	"fmt"

	lksdk "github.com/livekit/server-sdk-go/v2"
)

// Never connects: it only proves the package links without cgo.
func main() {
	r, err := lksdk.ConnectToRoomWithToken("ws://127.0.0.1:1", "x", &lksdk.RoomCallback{}, lksdk.WithAutoSubscribe(false))
	fmt.Println(r, err)
}
