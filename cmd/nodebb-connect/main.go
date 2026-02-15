package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http/cookiejar"
	"os"
	"sort"
	"strings"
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
	cleanAuthorLine := fs.Bool("clean-author-line", true, "Remove '**Oryginalny autor:** ...' line from edited posts")
	writeDelay := fs.Duration("write-delay", 0, "Delay between write requests (e.g. 200ms, 1s). Helps avoid rate limits.")

	tid := fs.Int("tid", 0, "Topic id (tid) to scan and reassign")
	userMapStr := fs.String("map", "", `Optional author mapping: "old1=new1,old2=new2"`)

	if err := fs.Parse(os.Args[1:]); err != nil {
		log.Fatal(err)
	}

	if *nodebbBase == "" {
		log.Fatal("missing required flag: -nodebb")
	}
	if *tid <= 0 {
		log.Fatal("missing required flag: -tid (must be > 0)")
	}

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
	}

	authorMap, err := nodebb.ParseAuthorMapping(*userMapStr)
	if err != nil {
		log.Fatalf("invalid -map: %v", err)
	}

	users, err := client.FetchUsers(ctx)
	if err != nil {
		log.Fatalf("fetch users: %v", err)
	}
	usernameToUID := nodebb.IndexUsersByUsername(users)

	topic, err := client.FetchTopicAll(ctx, *tid)

	if err != nil {
		log.Fatalf("fetch topic %d: %v", *tid, err)
	}
	if *verbose {
		fmt.Printf("✅ Topic %d: %s (posts=%d)\n", *tid, strings.TrimSpace(topic.Title), len(topic.Posts))
	}

	plan := nodebb.BuildReassignPlan(topic.Posts, usernameToUID, authorMap)
	pidsToClean := nodebb.PIDsWithOriginalAuthorMarker(topic.Posts)

	if len(plan.UnknownAuthors) > 0 && *verbose {
		sort.Strings(plan.UnknownAuthors)
		fmt.Printf("⚠️  Authors referenced in posts but not found as NodeBB users (after mapping): %s\n", strings.Join(plan.UnknownAuthors, ", "))
	}

	if len(plan.ChangesByUID) == 0 {
		fmt.Println("ℹ️  No posts to reassign (no '**Original author:**' markers found or no matches).")
		return
	}

	if *verbose {
		total := 0
		for uid, pids := range plan.ChangesByUID {
			total += len(pids)
			fmt.Printf("🧩 Will reassign %d posts to uid=%d\n", len(pids), uid)
		}
		fmt.Printf("➡️  Total posts to reassign: %d\n", total)
	}

	sleepWrite := func() {
		if *writeDelay > 0 {
			time.Sleep(*writeDelay)
		}
	}

	for uid, pids := range plan.ChangesByUID {
		sleepWrite()
		if err := client.ChangePostsOwner(ctx, pids, uid); err != nil {
			log.Fatalf("change owner (uid=%d, pids=%d): %v", uid, len(pids), err)
		}
		if *verbose {
			fmt.Printf("✅ Reassigned %d posts to uid=%d\n", len(pids), uid)
		}
	}

	if *cleanAuthorLine {
		if *verbose {
			fmt.Printf("🧹 Cleaning original-author marker from %d posts...\n", len(pidsToClean))
		}

		cleaned := 0
		skipped := 0

		for _, pid := range pidsToClean {
			raw, err := client.FetchPostRaw(ctx, pid)
			if err != nil {
				log.Fatalf("fetch post raw (pid=%d): %v", pid, err)
			}

			newRaw, changed := nodebb.StripOriginalAuthorLine(raw)
			if !changed {
				skipped++
				continue
			}
			sleepWrite()

			if err := client.EditPostContent(ctx, pid, newRaw); err != nil {
				log.Fatalf("edit post (pid=%d): %v", pid, err)
			}
			cleaned++
			if *verbose {
				fmt.Printf("✅ Cleaned pid=%d\n", pid)
			}
		}

		if *verbose {
			fmt.Printf("🧹 Done. Cleaned=%d, skipped=%d\n", cleaned, skipped)
		}
	}
}
