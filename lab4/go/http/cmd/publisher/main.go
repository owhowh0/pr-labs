package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"messagebroker/core"
	httpbroker "messagebroker/http"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func main() {
	if len(os.Args) < 4 || len(os.Args) > 5 {
		fmt.Fprintf(os.Stderr, "Usage: %s <broker_addr> <topic> <sender> [token]\n", os.Args[0])
		os.Exit(1)
	}

	baseURL := core.NormalizeAddr(os.Args[1])
	topic := os.Args[2]
	sender := os.Args[3]
	if !core.IsValidTopic(topic) {
		fmt.Fprintf(os.Stderr, "Invalid topic %q (use letters, digits, _, -)\n", topic)
		os.Exit(1)
	}

	token := ""
	if len(os.Args) == 5 {
		token = os.Args[4]
	} else {
		token = os.Getenv("BROKER_TOKEN")
	}

	endpoint := fmt.Sprintf("%s/topics/%s/messages", baseURL, url.PathEscape(topic))
	client := &http.Client{Timeout: 10 * time.Second}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 64*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		payload, err := json.Marshal(httpbroker.PublishRequest{
			Sender: sender,
			Body:   line,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "encode error: %v\n", err)
			continue
		}

		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			fmt.Fprintf(os.Stderr, "request error: %v\n", err)
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}

		resp, err := client.Do(req)
		if err != nil {
			fmt.Fprintf(os.Stderr, "publish error: %v\n", err)
			continue
		}

		rawBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusAccepted {
			var errResp httpbroker.ErrorResponse
			if json.Unmarshal(rawBody, &errResp) == nil && errResp.Error != "" {
				fmt.Fprintf(os.Stderr, "publish failed (%d): %s\n", resp.StatusCode, errResp.Error)
			} else {
				fmt.Fprintf(os.Stderr, "publish failed (%d): %s\n", resp.StatusCode, strings.TrimSpace(string(rawBody)))
			}
			continue
		}

		var msg core.Message
		if err := json.Unmarshal(rawBody, &msg); err != nil {
			fmt.Fprintf(os.Stderr, "decode response: %v\n", err)
			continue
		}
		fmt.Printf("sent #%d [%s]\n", msg.ID, msg.Topic)
	}

	if err := scanner.Err(); err != nil {
		fmt.Fprintf(os.Stderr, "stdin error: %v\n", err)
		os.Exit(1)
	}
}
