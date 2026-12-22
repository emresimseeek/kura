package store

import "net"

// waiting cannot be answered here without a question to the server.
func waiting(net.Conn) bool { return true }
