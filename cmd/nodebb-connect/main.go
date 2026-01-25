package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http/cookiejar"
	"os"
	"time"

	"nodebb-reassign-original-authors/internal/nodebb"
)

func main() {
	fs := flag.NewFlagSet("nodebb-connect", flag.ExitOnError)

	nodebbBase := fs.String("nodebb", "", "NodeBB base URL, e.g. http://localhost:4567")
	cookiesPath := fs.String("cookies", "", "Optional: Netscape cookies.txt file (for authenticated requests)")
	timeout := fs.Duration("timeout", 15*time.Second, "HTTP client timeout")
	ua := fs.String("ua", "nodebb-connect/1.0", "User-Agent")
	verbose := fs.Bool("v", true, "Verbose logging")

	if err := fs.Parse(os.Args[1:]); err != nil {
		log.Fatal(err)
	}

	_ = cookiesPath
	_ = timeout
	_ = ua
	_ = verbose

	if *nodebbBase == "" {
		log.Fatal("missing required flag: -nodebb")
	}

	// Cookie jar: either empty jar or loaded from Netscape cookies.txt
	var jar = func() (nodebb.CookieJar, error) {
		if *cookiesPath != "" {
			return nodebb.LoadNetscapeCookies(*nodebbBase, *cookiesPath)
		}
		return cookiejar.New(nil)
	}

	httpJar, err := jar()
	if err != nil {
		log.Fatalf("cookie jar: %v", err)
	}

	client, err := nodebb.NewClient(*nodebbBase, httpJar, *timeout, *ua)
	if err != nil {
		log.Fatalf("client: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	csrf, err := client.FetchCSRF(ctx)
	if err != nil {
		log.Fatalf("connect failed: %v", err)
	}

	me, meErr := client.FetchMe(ctx)

	if *verbose {
		fmt.Printf("✅ Connected to NodeBB: %s\n", client.BaseURL.String())
		fmt.Printf("✅ CSRF token fetched (length=%d)\n", len(csrf))

		if meErr == nil && me.Username != "" {
			fmt.Printf("✅ Authenticated as: %s (uid=%d)\n", me.Username, me.UID)
		} else if *cookiesPath != "" {
			fmt.Printf("⚠️  Could not confirm authenticated user (cookies provided). Details: %v\n", meErr)
		} else {
			fmt.Printf("ℹ️  No cookies provided; skipping authenticated check.\n")
		}
	} else {
		fmt.Println("ok")
	}
}
