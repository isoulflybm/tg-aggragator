package publisher

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"

	"tg_aggregator/internal/db"
)

type Logger interface {
	Printf(format string, v ...interface{})
}

func PublishPending(d *db.DB, log Logger) {
	pending, err := d.ListPendingPosts(50)
	if err != nil {
		log.Printf("publisher: list: %v", err)
		return
	}
	bots := map[string]*tgbotapi.BotAPI{}
	for _, p := range pending {
		bot, ok := bots[p.BotToken]
		if !ok {
			b, err := tgbotapi.NewBotAPI(p.BotToken)
			if err != nil {
				log.Printf("publisher: bot init: %v", err)
				d.MarkPost(p.ItemID, p.TargetID, "failed", err.Error())
				continue
			}
			bots[p.BotToken] = b
			bot = b
		}
		text := formatMessage(p)
		if err := sendPost(bot, p, text); err != nil {
			log.Printf("publisher: send: %v", err)
			d.MarkPost(p.ItemID, p.TargetID, "failed", err.Error())
			continue
		}
		d.MarkPost(p.ItemID, p.TargetID, "posted", "")
		log.Printf("publisher: posted item %d to target %d", p.ItemID, p.TargetID)
		time.Sleep(500 * time.Millisecond)
	}
}

func formatMessage(p db.PendingPost) string {
	title := escapeHTML(cleanUTF8(p.Title))
	content := escapeHTML(cleanUTF8(p.Content))
	if len(content) > 3500 {
		content = content[:3500] + "…"
	}
	msg := "<b>" + title + "</b>"
	if content != "" && content != title {
		msg += "\n\n" + content
	}
	if p.URL != "" {
		msg += fmt.Sprintf("\n\n<a href=\"%s\">Источник</a>", cleanUTF8(p.URL))
	}
	return msg
}

func escapeHTML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

func cleanUTF8(s string) string {
	return strings.ToValidUTF8(s, "")
}

type mediaEntry struct {
	Type string `json:"type"`
	URL  string `json:"url"`
	Path string `json:"path"`
}

func parseMedia(raw string) []mediaEntry {
	var list []mediaEntry
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil
	}
	return list
}

func baseChat(channelID string) tgbotapi.BaseChat {
	if strings.HasPrefix(channelID, "@") {
		return tgbotapi.BaseChat{ChannelUsername: channelID}
	}
	var id int64
	fmt.Sscan(channelID, &id)
	return tgbotapi.BaseChat{ChatID: id}
}

func sendPost(bot *tgbotapi.BotAPI, p db.PendingPost, text string) error {
	media := parseMedia(p.Media)
	bc := baseChat(p.ChannelID)
	if len(media) == 0 {
		var msg tgbotapi.MessageConfig
		if strings.HasPrefix(p.ChannelID, "@") {
			msg = tgbotapi.NewMessageToChannel(p.ChannelID, text)
		} else {
			var id int64
			fmt.Sscan(p.ChannelID, &id)
			msg = tgbotapi.NewMessage(id, text)
		}
		msg.ParseMode = "HTML"
		msg.DisableWebPagePreview = false
		_, err := bot.Send(msg)
		return err
	}
	// single image
	if len(media) == 1 && media[0].Type == "image" {
		f := mediaFile(media[0])
		photo := tgbotapi.PhotoConfig{
			BaseFile: tgbotapi.BaseFile{BaseChat: bc, File: f},
			Caption:  text,
			ParseMode: "HTML",
		}
		_, err := bot.Send(photo)
		return err
	}
	// single video
	if len(media) == 1 && media[0].Type == "video" {
		f := mediaFile(media[0])
		video := tgbotapi.VideoConfig{
			BaseFile:  tgbotapi.BaseFile{BaseChat: bc, File: f},
			Caption:   text,
			ParseMode: "HTML",
		}
		_, err := bot.Send(video)
		return err
	}
	// media group
	var group []interface{}
	for i, m := range media {
		f := mediaFile(m)
		var im interface{}
		if m.Type == "video" {
			v := tgbotapi.NewInputMediaVideo(f)
			if i == 0 {
				v.Caption = text
				v.ParseMode = "HTML"
			}
			im = v
		} else {
			p := tgbotapi.NewInputMediaPhoto(f)
			if i == 0 {
				p.Caption = text
				p.ParseMode = "HTML"
			}
			im = p
		}
		group = append(group, im)
	}
	mg := tgbotapi.MediaGroupConfig{ChannelUsername: bc.ChannelUsername, ChatID: bc.ChatID, Media: group}
	_, err := bot.Send(mg)
	return err
}

func mediaFile(m mediaEntry) tgbotapi.RequestFileData {
	if m.Path != "" {
		return tgbotapi.FilePath(m.Path)
	}
	return tgbotapi.FileURL(m.URL)
}