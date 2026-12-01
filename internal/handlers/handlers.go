package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"tg_aggregator/internal/auth"
	"tg_aggregator/internal/collector"
	"tg_aggregator/internal/db"
	"tg_aggregator/internal/publisher"
	"tg_aggregator/internal/ui"
)

type Handler struct {
	DB     *db.DB
	Logger interface{ Printf(string, ...interface{}) }

	sessions map[string]int64
	mu       sync.Mutex

	tpls map[string]*template.Template
}

func New(d *db.DB, log interface{ Printf(string, ...interface{}) }) *Handler {
	h := &Handler{DB: d, Logger: log, sessions: map[string]int64{}}
	h.loadTemplates()
	return h
}

func (h *Handler) loadTemplates() {
	h.tpls = map[string]*template.Template{}
	pages := []string{"login.html", "dashboard.html", "sources.html", "source_form.html", "targets.html", "target_form.html", "users.html", "user_form.html", "items.html", "posts.html"}
	funcs := template.FuncMap{
		"contains": func(list []int64, v int64) bool {
			for _, x := range list {
				if x == v {
					return true
				}
			}
			return false
		},
	}
	for _, p := range pages {
		t, err := template.New("base.html").Funcs(funcs).ParseFS(ui.Templates, "templates/base.html", "templates/"+p)
		if err != nil {
			panic(err)
		}
		h.tpls[p] = t
	}
}

func (h *Handler) render(c *gin.Context, name string, data gin.H) {
	t, ok := h.tpls[name]
	if !ok {
		c.String(500, "template not found")
		return
	}
	// inject user & flash
	if u := h.currentUser(c); u != nil {
		data["User"] = u
	}
	if f, err := c.Cookie("flash"); err == nil && f != "" {
		parts := strings.SplitN(f, ":", 2)
		if len(parts) == 2 {
			data["FlashType"] = parts[0]
			data["Flash"] = parts[1]
		}
		c.SetCookie("flash", "", -1, "/", "", false, true)
	}
	c.Status(http.StatusOK)
	c.Header("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(c.Writer, "base.html", data); err != nil {
		h.Logger.Printf("render %s: %v", name, err)
	}
}

func (h *Handler) setFlash(c *gin.Context, typ, msg string) {
	c.SetCookie("flash", typ+":"+msg, 3600, "/", "", false, true)
}

// ---- session helpers ----

func (h *Handler) createSession(userID int64) string {
	token := auth.NewSessionToken()
	h.mu.Lock()
	h.sessions[token] = userID
	h.mu.Unlock()
	return token
}

func (h *Handler) currentUser(c *gin.Context) *db.User {
	token, err := c.Cookie("session")
	if err != nil {
		return nil
	}
	h.mu.Lock()
	uid, ok := h.sessions[token]
	h.mu.Unlock()
	if !ok {
		return nil
	}
	u, err := h.DB.GetUserByID(uid)
	if err != nil {
		return nil
	}
	return u
}

func (h *Handler) requireAuth(c *gin.Context) {
	if h.currentUser(c) == nil {
		c.Redirect(http.StatusFound, "/login")
		c.Abort()
		return
	}
	c.Next()
}

func (h *Handler) requireAdmin(c *gin.Context) {
	u := h.currentUser(c)
	if u == nil || !u.IsAdmin {
		h.setFlash(c, "err", "admin only")
		c.Redirect(http.StatusFound, "/")
		c.Abort()
		return
	}
	c.Next()
}

// ---- routes registration ----

func (h *Handler) Register(r *gin.Engine) {
	r.GET("/login", h.loginPage)
	r.POST("/login", h.loginPost)
	r.GET("/logout", h.logout)
	r.POST("/logout", h.logout)

	authed := r.Group("/")
	authed.Use(h.requireAuth)
	{
		authed.GET("/", h.dashboard)
		authed.POST("/admin/collect", h.collectNow)
		authed.POST("/admin/publish", h.publishNow)
		authed.POST("/admin/retry", h.retryFailed)

		authed.GET("/admin/sources", h.sourcesList)
		authed.GET("/admin/sources/new", h.sourceNew)
		authed.POST("/admin/sources", h.sourceCreate)
		authed.GET("/admin/sources/:id/edit", h.sourceEdit)
		authed.POST("/admin/sources/:id", h.sourceUpdate)
		authed.POST("/admin/sources/:id/delete", h.sourceDelete)
		authed.POST("/admin/sources/:id/collect", h.sourceCollect)

		authed.GET("/admin/targets", h.targetsList)
		authed.GET("/admin/targets/new", h.targetNew)
		authed.POST("/admin/targets", h.targetCreate)
		authed.GET("/admin/targets/:id/edit", h.targetEdit)
		authed.POST("/admin/targets/:id", h.targetUpdate)
		authed.POST("/admin/targets/:id/delete", h.targetDelete)

		authed.GET("/admin/items", h.itemsList)
	authed.GET("/admin/publications", h.publicationsList)
	authed.GET("/admin/publications/new", h.publicationNew)
	authed.POST("/admin/publications", h.publicationCreate)
	authed.GET("/admin/posts", h.postsList)

		admin := authed.Group("/admin")
		admin.Use(h.requireAdmin)
		{
			admin.GET("/users", h.usersList)
			admin.GET("/users/new", h.userNew)
			admin.POST("/users", h.userCreate)
		}
	}
}

// ---- auth handlers ----

func (h *Handler) loginPage(c *gin.Context) {
	if h.currentUser(c) != nil {
		c.Redirect(http.StatusFound, "/")
		return
	}
	h.render(c, "login.html", gin.H{"Title": "Login"})
}

func (h *Handler) loginPost(c *gin.Context) {
	username := strings.TrimSpace(c.PostForm("username"))
	password := c.PostForm("password")
	u, err := h.DB.GetUserByUsername(username)
	if err != nil || !auth.CheckPassword(u.PasswordHash, password) {
		h.setFlash(c, "err", "invalid credentials")
		c.Redirect(http.StatusFound, "/login")
		return
	}
	token := h.createSession(u.ID)
	c.SetCookie("session", token, 86400*7, "/", "", false, true)
	c.Redirect(http.StatusFound, "/")
}

func (h *Handler) logout(c *gin.Context) {
	if token, err := c.Cookie("session"); err == nil {
		h.mu.Lock()
		delete(h.sessions, token)
		h.mu.Unlock()
	}
	c.SetCookie("session", "", -1, "/", "", false, true)
	c.Redirect(http.StatusFound, "/login")
}

// ---- dashboard ----

func (h *Handler) dashboard(c *gin.Context) {
	srcs, _ := h.DB.ListSources()
	tgts, _ := h.DB.ListTargets()
	itemsCount, _ := h.DB.CountItems()
	users, _ := h.DB.ListUsers()
	h.render(c, "dashboard.html", gin.H{
		"Title":        "Dashboard",
		"SourcesCount": len(srcs),
		"TargetsCount": len(tgts),
		"ItemsCount":   itemsCount,
		"UsersCount":   len(users),
	})
}

// ---- sources ----

func (h *Handler) sourcesList(c *gin.Context) {
	srcs, _ := h.DB.ListSources()
	h.render(c, "sources.html", gin.H{"Title": "Sources", "Sources": srcs})
}

func (h *Handler) sourceNew(c *gin.Context) {
	tgts, _ := h.DB.ListTargets()
	h.render(c, "source_form.html", gin.H{
		"Title":   "New source",
		"Source":  db.Source{Type: "rss", TargetMode: "all", Enabled: true},
		"Targets": tgts,
	})
}

func (h *Handler) sourceCreate(c *gin.Context) {
	s := parseSource(c)
	id, err := h.DB.CreateSource(s)
	if err != nil {
		h.setFlash(c, "err", "create failed: "+err.Error())
		c.Redirect(http.StatusFound, "/admin/sources/new")
		return
	}
	h.DB.BackfillSource(id)
	h.setFlash(c, "ok", "source created")
	c.Redirect(http.StatusFound, "/admin/sources")
}

func (h *Handler) sourceEdit(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	s, err := h.DB.GetSource(id)
	if err != nil {
		h.setFlash(c, "err", "not found")
		c.Redirect(http.StatusFound, "/admin/sources")
		return
	}
	tgts, _ := h.DB.ListTargets()
	h.render(c, "source_form.html", gin.H{"Title": "Edit source", "Source": *s, "Targets": tgts})
}

func (h *Handler) sourceUpdate(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	s := parseSource(c)
	s.ID = id
	if err := h.DB.UpdateSource(s); err != nil {
		h.setFlash(c, "err", "update failed: "+err.Error())
	} else {
		h.DB.BackfillSource(id)
		h.setFlash(c, "ok", "updated")
	}
	c.Redirect(http.StatusFound, "/admin/sources")
}

func (h *Handler) sourceDelete(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	h.DB.DeleteSource(id)
	h.setFlash(c, "ok", "deleted")
	c.Redirect(http.StatusFound, "/admin/sources")
}

func (h *Handler) sourceCollect(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	collector.CollectSource(h.DB, id, h.Logger)
	h.setFlash(c, "ok", "collection triggered")
	c.Redirect(http.StatusFound, "/admin/sources")
}

func (h *Handler) collectNow(c *gin.Context) {
	collector.CollectAll(h.DB, h.Logger)
	h.setFlash(c, "ok", "collection triggered")
	c.Redirect(http.StatusFound, "/")
}

func (h *Handler) publishNow(c *gin.Context) {
	publisher.PublishPending(h.DB, h.Logger)
	h.setFlash(c, "ok", "publish triggered")
	c.Redirect(http.StatusFound, "/")
}

func (h *Handler) retryFailed(c *gin.Context) {
	n, err := h.DB.ResetFailedPosts()
	if err != nil {
		h.setFlash(c, "err", err.Error())
		c.Redirect(http.StatusFound, "/")
		return
	}
	publisher.PublishPending(h.DB, h.Logger)
	h.setFlash(c, "ok", "retried "+strconv.FormatInt(n, 10)+" failed posts")
	c.Redirect(http.StatusFound, "/")
}

func parseSource(c *gin.Context) db.Source {
	enabled := c.PostForm("enabled") == "1"
	mode := c.PostForm("target_mode")
	if mode == "" {
		mode = "all"
	}
	targets := []int64{}
	for _, v := range c.PostFormArray("targets") {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			targets = append(targets, id)
		}
	}
	return db.Source{
		Name:            strings.TrimSpace(c.PostForm("name")),
		Type:            c.PostForm("type"),
		Location:        strings.TrimSpace(c.PostForm("location")),
		IncludeKeywords: strings.TrimSpace(c.PostForm("include_keywords")),
		ExcludeKeywords: strings.TrimSpace(c.PostForm("exclude_keywords")),
		TargetMode:      mode,
		Enabled:         enabled,
		Targets:         targets,
	}
}

// ---- targets ----

func (h *Handler) targetsList(c *gin.Context) {
	tgts, _ := h.DB.ListTargets()
	h.render(c, "targets.html", gin.H{"Title": "Targets", "Targets": tgts})
}

func (h *Handler) targetNew(c *gin.Context) {
	h.render(c, "target_form.html", gin.H{"Title": "New target", "Target": db.TargetChannel{}})
}

func (h *Handler) targetCreate(c *gin.Context) {
	name := strings.TrimSpace(c.PostForm("name"))
	token := strings.TrimSpace(c.PostForm("bot_token"))
	channel := strings.TrimSpace(c.PostForm("channel_id"))
	id, err := h.DB.CreateTarget(name, token, channel)
	if err != nil {
		h.setFlash(c, "err", err.Error())
		c.Redirect(http.StatusFound, "/admin/targets/new")
		return
	}
	h.DB.BackfillTarget(id)
	h.setFlash(c, "ok", "created")
	c.Redirect(http.StatusFound, "/admin/targets")
}

func (h *Handler) targetEdit(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	t, err := h.DB.GetTarget(id)
	if err != nil {
		h.setFlash(c, "err", "not found")
		c.Redirect(http.StatusFound, "/admin/targets")
		return
	}
	h.render(c, "target_form.html", gin.H{"Title": "Edit target", "Target": *t})
}

func (h *Handler) targetUpdate(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	name := strings.TrimSpace(c.PostForm("name"))
	token := strings.TrimSpace(c.PostForm("bot_token"))
	channel := strings.TrimSpace(c.PostForm("channel_id"))
	if err := h.DB.UpdateTarget(id, name, token, channel); err != nil {
		h.setFlash(c, "err", err.Error())
	} else {
		h.DB.BackfillTarget(id)
		h.setFlash(c, "ok", "updated")
	}
	c.Redirect(http.StatusFound, "/admin/targets")
}

func (h *Handler) targetDelete(c *gin.Context) {
	id, _ := strconv.ParseInt(c.Param("id"), 10, 64)
	h.DB.DeleteTarget(id)
	h.setFlash(c, "ok", "deleted")
	c.Redirect(http.StatusFound, "/admin/targets")
}

// ---- items ----

func (h *Handler) itemsList(c *gin.Context) {
	items, _ := h.DB.ListRecentItems(100)
	h.render(c, "items.html", gin.H{"Title": "Items", "Items": items})
}

func (h *Handler) postsList(c *gin.Context) {
	posts, _ := h.DB.ListPosts(200)
	h.render(c, "posts.html", gin.H{"Title": "Posts", "Posts": posts})
}

// ---- users ----

func (h *Handler) usersList(c *gin.Context) {
	users, _ := h.DB.ListUsers()
	h.render(c, "users.html", gin.H{"Title": "Users", "Users": users})
}

func (h *Handler) userNew(c *gin.Context) {
	h.render(c, "user_form.html", gin.H{"Title": "New user"})
}

func (h *Handler) userCreate(c *gin.Context) {
	username := strings.TrimSpace(c.PostForm("username"))
	password := c.PostForm("password")
	isAdmin := c.PostForm("is_admin") == "1"
	if username == "" || password == "" {
		h.setFlash(c, "err", "username/password required")
		c.Redirect(http.StatusFound, "/admin/users/new")
		return
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		h.setFlash(c, "err", err.Error())
		c.Redirect(http.StatusFound, "/admin/users/new")
		return
	}
	if _, err := h.DB.CreateUser(username, hash, isAdmin); err != nil {
		h.setFlash(c, "err", err.Error())
		c.Redirect(http.StatusFound, "/admin/users/new")
		return
	}
	h.setFlash(c, "ok", "user created")
	c.Redirect(http.StatusFound, "/admin/users")
}

// ---- publications (manual posts) ----

func (h *Handler) publicationsList(c *gin.Context) {
	items, _ := h.DB.ListRecentItems(200)
	srcs, _ := h.DB.ListSources()
	srcType := map[int64]string{}
	for _, s := range srcs {
		srcType[s.ID] = s.Type
	}
	var manualItems []db.Item
	for _, it := range items {
		if srcType[it.SourceID] == "manual" {
			manualItems = append(manualItems, it)
		}
	}
	h.render(c, "publications.html", gin.H{"Title": "Publications", "Items": manualItems})
}

func (h *Handler) publicationNew(c *gin.Context) {
	srcs, _ := h.DB.ListSources()
	var manualSrcs []db.Source
	for _, s := range srcs {
		if s.Type == "manual" {
			manualSrcs = append(manualSrcs, s)
		}
	}
	tgts, _ := h.DB.ListTargets()
	selected := int64(0)
	if len(manualSrcs) > 0 {
		selected = manualSrcs[0].ID
	}
	h.render(c, "publication_form.html", gin.H{
		"Title":         "New publication",
		"Sources":       manualSrcs,
		"Targets":       tgts,
		"SelectedSource": selected,
	})
}

func (h *Handler) publicationCreate(c *gin.Context) {
	title := strings.TrimSpace(c.PostForm("title"))
	content := c.PostForm("content")
	sourceID, _ := strconv.ParseInt(c.PostForm("source_id"), 10, 64)

	if sourceID == 0 {
		srcs, _ := h.DB.ListSources()
		for _, s := range srcs {
			if s.Type == "manual" {
				sourceID = s.ID
				break
			}
		}
	}
	if sourceID == 0 {
		id, err := h.DB.CreateSource(db.Source{Name: "Ручные публикации", Type: "manual", TargetMode: "all", Enabled: true})
		if err != nil {
			h.setFlash(c, "err", err.Error())
			c.Redirect(http.StatusFound, "/admin/publications/new")
			return
		}
		sourceID = id
	}

	type mediaEntry struct {
		Type string `json:"type"`
		URL  string `json:"url,omitempty"`
		Path string `json:"path,omitempty"`
	}
	var list []mediaEntry

	for _, line := range strings.Split(c.PostForm("image_urls"), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			list = append(list, mediaEntry{Type: "image", URL: line})
		}
	}
	for _, line := range strings.Split(c.PostForm("video_urls"), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			list = append(list, mediaEntry{Type: "video", URL: line})
		}
	}

	if form, err := c.MultipartForm(); err == nil {
		files := form.File["images"]
		os.MkdirAll("uploads", 0755)
		for _, f := range files {
			ext := filepath.Ext(f.Filename)
			name := filepath.Join("uploads", fmt.Sprintf("%d%s", time.Now().UnixNano(), ext))
			if err := c.SaveUploadedFile(f, name); err != nil {
				continue
			}
			list = append(list, mediaEntry{Type: "image", Path: name})
		}
	}

	mediaJSON, _ := json.Marshal(list)

	targets := []int64{}
	for _, v := range c.PostFormArray("targets") {
		if id, err := strconv.ParseInt(v, 10, 64); err == nil {
			targets = append(targets, id)
		}
	}
	if len(targets) == 0 {
		src, _ := h.DB.GetSource(sourceID)
		allTgts, _ := h.DB.ListTargets()
		if src != nil {
			targets = h.DB.TargetsForSource(*src, allTgts)
		}
	}

	item := db.Item{
		SourceID:    sourceID,
		Title:       title,
		Content:     content,
		Hash:        hashString(title + time.Now().String()),
		Media:       string(mediaJSON),
		CollectedAt: time.Now(),
	}
	id, _, err := h.DB.InsertItem(item)
	if err != nil {
		h.setFlash(c, "err", err.Error())
		c.Redirect(http.StatusFound, "/admin/publications/new")
		return
	}
	h.DB.CreateItemPosts(id, targets)
	h.setFlash(c, "ok", "publication queued")
	c.Redirect(http.StatusFound, "/admin/publications")
}

func hashString(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}
