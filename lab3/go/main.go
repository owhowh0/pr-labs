package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

func main() {
	if len(os.Args) < 4 || len(os.Args) > 5 {
		fmt.Fprintf(os.Stderr, "Usage: %s <name> <port> <passphrase> [broadcast_ip]\n", os.Args[0])
		os.Exit(1)
	}

	name := os.Args[1]
	port, err := strconv.Atoi(os.Args[2])
	if err != nil {
		fmt.Fprintf(os.Stderr, "Invalid port: %s\n", os.Args[2])
		os.Exit(1)
	}
	passphrase := os.Args[3]

	bcastIP := defaultBroadcastIP()
	if len(os.Args) == 5 {
		bcastIP = net.ParseIP(os.Args[4]).To4()
		if bcastIP == nil {
			fmt.Fprintf(os.Stderr, "Invalid broadcast IPv4: %s\n", os.Args[4])
			os.Exit(1)
		}
	}

	logPath := fmt.Sprintf("chat_%s_%d.log", name, port)
	peer, err := NewPeer(name, port, passphrase, bcastIP, logPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}

	if err := peer.Start(); err != nil {
		fmt.Printf("* Error: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("* Joined as %s on port %d (broadcast %s, unicast %s, log: %s)\n",
		name, port, bcastIP.String(), peer.peerConn.LocalAddr().String(), logPath)

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 64*1024)

	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}

		if strings.HasPrefix(trimmed, "/") {
			switch {
			case trimmed == "/self" || strings.HasPrefix(trimmed, "/self "):
				text := strings.TrimSpace(strings.TrimPrefix(trimmed, "/self"))
				if text == "" {
					fmt.Println("* Usage: /self <text>")
					continue
				}
				if err := peer.SendSelf(text); err != nil {
					fmt.Printf("* Error: %v\n", err)
				}	
			case trimmed == "/quit":
				peer.Quit()
				return
			case trimmed == "/users":
				peer.PrintUsers()
			case trimmed == "/msg" || strings.HasPrefix(trimmed, "/msg "):
				rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "/msg"))
				idx := strings.IndexAny(rest, " \t")
				if idx <= 0 {
					fmt.Println("* Usage: /msg <name> <text>")
					continue
				}
				to := rest[:idx]
				text := strings.TrimLeft(rest[idx+1:], " \t")
				if text == "" {
					fmt.Println("* Usage: /msg <name> <text>")
					continue
				}
				if err := peer.SendPrivate(to, text); err != nil {
					fmt.Printf("* Error: %v\n", err)
				}
			default:
				fmt.Println("* Commands: /msg <name> <text>, /users, /quit")
			}
			continue
		}

		if err := peer.SendGeneral(line); err != nil {
			fmt.Printf("* Error: %v\n", err)
		}
	}

	peer.Quit()
}
