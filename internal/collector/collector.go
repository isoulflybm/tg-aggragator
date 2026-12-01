package collector

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/gocolly/colly/v2"
	"github.com/mmcdole/gofeed"

	"tg_aggregator/internal/db"
)

type Logger interface {
	Printf(format string, v ...interface{})
}

func BackfillPendingPosts(d *db.DB, log Logger) {
	items, err := d.ListAllItems()
	if err != nil {
		log.Printf("collector: backfill list items: %v", err)
		return
	}
	sources, _ := d.ListSources()
	srcMap := map[int64]db.Source{}
	for _, s := range sources {
		srcMap[s.ID] = s
	}
	targets, _ := d.ListTargets()
	for _, it := range items {
		s, ok := srcMap[it.SourceID]
		if !ok {
			continue
		}
		eligible := d.TargetsForSource(s, targets)
		d.CreateItemPosts(it.ID, eligible)
	}
	log.Printf("collector: backfill done (%d items)", len(items))
}

func CollectAll(d *db.DB, log Logger) {
	BackfillPendingPosts(d, log)
	sources, err := d.ListEnabledSources()
	if err != nil {
		log.Printf("collector: list sources: %v", err)
		return
	}
	targets, _ := d.ListTargets()
	for _, s := range sources {
		collectSource(d, s, targets, log)
	}
}

func CollectSource(d *db.DB, sourceID int64, log Logger) {
	s, err := d.GetSource(sourceID)
	if err != nil {
		log.Printf("collector: get source: %v", err)
		return
	}
	if !s.Enabled {
		return
	}
	targets, _ := d.ListTargets()
	collectSource(d, *s, targets, log)
}

func collectSource(d *db.DB, s db.Source, targets []db.TargetChannel, log Logger) {
	items, err := fetch(s)
	if err != nil {
		log.Printf("collector: source %d (%s): %v", s.ID, s.Name, err)
		return
	}
	eligible := d.TargetsForSource(s, targets)
	for _, it := range items {
		if !passFilter(s, it) {
			continue
		}
		h := hashItem(it)
		item := db.Item{
			SourceID:    s.ID,
			Title:       strings.ToValidUTF8(it.Title, ""),
			Content:     strings.ToValidUTF8(it.Content, ""),
			URL:         strings.ToValidUTF8(it.URL, ""),
			Hash:        h,
			PublishedAt: it.PublishedAt,
			CollectedAt: time.Now(),
		}
		id, inserted, err := d.InsertItem(item)
		if err != nil {
			log.Printf("collector: insert: %v", err)
			continue
		}
		if inserted {
			d.CreateItemPosts(id, eligible)
			log.Printf("collector: new item %d from source %d", id, s.ID)
		}
	}
}

func passFilter(s db.Source, it db.RawItem) bool {
	text := strings.ToLower(it.Title + " " + it.Content)
	// include
	inc := splitCSV(s.IncludeKeywords)
	if len(inc) > 0 {
		ok := false
		for _, k := range inc {
			if strings.Contains(text, strings.ToLower(strings.TrimSpace(k))) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	exc := splitCSV(s.ExcludeKeywords)
	for _, k := range exc {
		if k == "" {
			continue
		}
		if strings.Contains(text, strings.ToLower(strings.TrimSpace(k))) {
			return false
		}
	}
	return true
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func hashItem(it db.RawItem) string {
	h := sha256.Sum256([]byte(it.URL + "|" + it.Title))
	return hex.EncodeToString(h[:])
}

func fetch(s db.Source) ([]db.RawItem, error) {
	switch s.Type {
	case "rss":
		return fetchRSS(s.Location)
	case "telegram":
		return fetchTelegram(s.Location)
	case "web":
		return fetchWeb(s.Location)
	case "manual":
		return nil, nil
	default:
		return nil, fmt.Errorf("unknown source type %s", s.Type)
	}
}

func fetchRSS(url string) ([]db.RawItem, error) {
	fp := gofeed.NewParser()
	feed, err := fp.ParseURL(url)
	if err != nil {
		return nil, err
	}
	var out []db.RawItem
	for _, it := range feed.Items {
		ri := db.RawItem{Title: it.Title, Content: it.Description, URL: it.Link}
		if it.PublishedParsed != nil {
			t := *it.PublishedParsed
			ri.PublishedAt = &t
		}
		if it.Content != "" {
			ri.Content = it.Content
		}
		out = append(out, ri)
	}
	return out, nil
}

func fetchTelegram(username string) ([]db.RawItem, error) {
	username = strings.TrimPrefix(strings.TrimSpace(username), "@")
	url := "https://t.me/s/" + username
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("status %d: %s", resp.StatusCode, string(b)[:min(200, len(b))])
	}
	doc, err := goquery.NewDocumentFromReader(resp.Body)
	if err != nil {
		return nil, err
	}
	var out []db.RawItem
	doc.Find(".tgme_widget_message").Each(func(i int, sel *goquery.Selection) {
		text := strings.TrimSpace(sel.Find(".tgme_widget_message_text").Text())
		msgLink, _ := sel.Find(".tgme_widget_message_date").Attr("href")
		if msgLink == "" {
			// try data-post
			if dp, ok := sel.Attr("data-post"); ok {
				msgLink = "https://t.me/" + dp
			}
		}
		if text == "" && msgLink == "" {
			return
		}
		title := text
		if len(title) > 120 {
			title = title[:120] + "…"
		}
		out = append(out, db.RawItem{Title: title, Content: text, URL: msgLink})
	})
	return out, nil
}

func fetchWeb(pageURL string) ([]db.RawItem, error) {
	c := colly.NewCollector()
	c.UserAgent = "tg_aggregator/1.0"
	var out []db.RawItem
	seen := map[string]bool{}
	c.OnHTML("a[href]", func(e *colly.HTMLElement) {
		link := e.Request.AbsoluteURL(e.Attr("href"))
		text := strings.TrimSpace(e.Text)
		if link == "" || text == "" {
			return
		}
		if seen[link] {
			return
		}
		seen[link] = true
		// only same host-ish: skip anchors/mailto
		if strings.HasPrefix(link, "mailto:") || strings.HasPrefix(link, "javascript:") {
			return
		}
		out = append(out, db.RawItem{Title: text, Content: text, URL: link})
	})
	err := c.Visit(pageURL)
	if err != nil {
		return nil, err
	}
	// cap
	if len(out) > 50 {
		out = out[:50]
	}
	return out, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
