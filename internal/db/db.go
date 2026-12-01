package db

import (
	"database/sql"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type DB struct {
	*sql.DB
}

func Open(path string) (*DB, error) {
	d, err := sql.Open("sqlite3", path+"?_foreign_keys=on&_journal_mode=WAL")
	if err != nil {
		return nil, err
	}
	if err := d.Ping(); err != nil {
		return nil, err
	}
	db := &DB{d}
	if err := db.migrate(); err != nil {
		return nil, err
	}
	return db, nil
}

func (d *DB) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE NOT NULL,
			password_hash TEXT NOT NULL,
			is_admin INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS target_channels (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			bot_token TEXT NOT NULL,
			channel_id TEXT NOT NULL,
			created_at DATETIME NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS sources (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			type TEXT NOT NULL,
			location TEXT NOT NULL,
			include_keywords TEXT,
			exclude_keywords TEXT,
			target_mode TEXT NOT NULL DEFAULT 'all',
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at DATETIME NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS source_targets (
			source_id INTEGER NOT NULL,
			target_channel_id INTEGER NOT NULL,
			PRIMARY KEY(source_id, target_channel_id),
			FOREIGN KEY(source_id) REFERENCES sources(id) ON DELETE CASCADE,
			FOREIGN KEY(target_channel_id) REFERENCES target_channels(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			source_id INTEGER NOT NULL,
			title TEXT,
			content TEXT,
			url TEXT,
			hash TEXT UNIQUE NOT NULL,
			media TEXT,
			published_at DATETIME,
			collected_at DATETIME NOT NULL,
			FOREIGN KEY(source_id) REFERENCES sources(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS item_posts (
			item_id INTEGER NOT NULL,
			target_channel_id INTEGER NOT NULL,
			status TEXT NOT NULL DEFAULT 'pending',
			error TEXT,
			posted_at DATETIME,
			PRIMARY KEY(item_id, target_channel_id),
			FOREIGN KEY(item_id) REFERENCES items(id) ON DELETE CASCADE,
			FOREIGN KEY(target_channel_id) REFERENCES target_channels(id) ON DELETE CASCADE
		);`,
	}
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			return err
		}
	}
	// backward-compat: add media column if missing
	d.Exec(`ALTER TABLE items ADD COLUMN media TEXT`)
	return nil
}

// ---- Users ----

type User struct {
	ID           int64
	Username     string
	PasswordHash string
	IsAdmin      bool
	CreatedAt    time.Time
}

func (d *DB) CreateUser(username, hash string, admin bool) (int64, error) {
	res, err := d.Exec(`INSERT INTO users(username,password_hash,is_admin,created_at) VALUES(?,?,?,?)`,
		username, hash, boolInt(admin), time.Now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) GetUserByUsername(username string) (*User, error) {
	row := d.QueryRow(`SELECT id,username,password_hash,is_admin,created_at FROM users WHERE username=?`, username)
	u := &User{}
	var ia int
	var created string
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &ia, &created); err != nil {
		return nil, err
	}
	u.IsAdmin = ia == 1
	u.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
	if u.CreatedAt.IsZero() {
		// try RFC3339
		u.CreatedAt, _ = time.Parse(time.RFC3339, created)
	}
	return u, nil
}

func (d *DB) GetUserByID(id int64) (*User, error) {
	row := d.QueryRow(`SELECT id,username,password_hash,is_admin,created_at FROM users WHERE id=?`, id)
	u := &User{}
	var ia int
	var created string
	if err := row.Scan(&u.ID, &u.Username, &u.PasswordHash, &ia, &created); err != nil {
		return nil, err
	}
	u.IsAdmin = ia == 1
	u.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
	if u.CreatedAt.IsZero() {
		u.CreatedAt, _ = time.Parse(time.RFC3339, created)
	}
	return u, nil
}

func (d *DB) ListUsers() ([]User, error) {
	rows, err := d.Query(`SELECT id,username,is_admin,created_at FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Scan() == nil {
	}
	rows2, _ := d.Query(`SELECT id,username,is_admin,created_at FROM users ORDER BY id`)
	defer rows2.Close()
	for rows2.Next() {
		u := User{}
		var ia int
		var created string
		if err := rows2.Scan(&u.ID, &u.Username, &ia, &created); err != nil {
			return nil, err
		}
		u.IsAdmin = ia == 1
		u.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		if u.CreatedAt.IsZero() {
			u.CreatedAt, _ = time.Parse(time.RFC3339, created)
		}
		out = append(out, u)
	}
	return out, nil
}

func (d *DB) CountItems() (int, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(*) FROM items`).Scan(&n)
	return n, err
}

func (d *DB) CountUsers() (int, error) {
	var n int
	err := d.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// ---- Target channels ----

type TargetChannel struct {
	ID        int64
	Name      string
	BotToken  string
	ChannelID string
	CreatedAt time.Time
}

func (d *DB) CreateTarget(name, token, channelID string) (int64, error) {
	res, err := d.Exec(`INSERT INTO target_channels(name,bot_token,channel_id,created_at) VALUES(?,?,?,?)`,
		name, token, channelID, time.Now())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) ListTargets() ([]TargetChannel, error) {
	rows, err := d.Query(`SELECT id,name,bot_token,channel_id,created_at FROM target_channels ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TargetChannel
	for rows.Next() {
		t := TargetChannel{}
		var created string
		if err := rows.Scan(&t.ID, &t.Name, &t.BotToken, &t.ChannelID, &created); err != nil {
			return nil, err
		}
		t.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		if t.CreatedAt.IsZero() {
			t.CreatedAt, _ = time.Parse(time.RFC3339, created)
		}
		out = append(out, t)
	}
	return out, nil
}

func (d *DB) GetTarget(id int64) (*TargetChannel, error) {
	row := d.QueryRow(`SELECT id,name,bot_token,channel_id,created_at FROM target_channels WHERE id=?`, id)
	t := &TargetChannel{}
	var created string
	if err := row.Scan(&t.ID, &t.Name, &t.BotToken, &t.ChannelID, &created); err != nil {
		return nil, err
	}
	t.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
	if t.CreatedAt.IsZero() {
		t.CreatedAt, _ = time.Parse(time.RFC3339, created)
	}
	return t, nil
}

func (d *DB) DeleteTarget(id int64) error {
	_, err := d.Exec(`DELETE FROM target_channels WHERE id=?`, id)
	return err
}

func (d *DB) UpdateTarget(id int64, name, token, channelID string) error {
	_, err := d.Exec(`UPDATE target_channels SET name=?,bot_token=?,channel_id=? WHERE id=?`, name, token, channelID, id)
	return err
}

// ---- Sources ----

type Source struct {
	ID              int64
	Name            string
	Type            string
	Location        string
	IncludeKeywords string
	ExcludeKeywords string
	TargetMode      string // all/selected
	Enabled         bool
	CreatedAt       time.Time
	Targets         []int64
}

func (d *DB) CreateSource(s Source) (int64, error) {
	res, err := d.Exec(`INSERT INTO sources(name,type,location,include_keywords,exclude_keywords,target_mode,enabled,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		s.Name, s.Type, s.Location, s.IncludeKeywords, s.ExcludeKeywords, s.TargetMode, boolInt(s.Enabled), time.Now())
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if s.TargetMode == "selected" {
		for _, t := range s.Targets {
			d.Exec(`INSERT OR IGNORE INTO source_targets(source_id,target_channel_id) VALUES(?,?)`, id, t)
		}
	}
	return id, nil
}

func (d *DB) UpdateSource(s Source) error {
	_, err := d.Exec(`UPDATE sources SET name=?,type=?,location=?,include_keywords=?,exclude_keywords=?,target_mode=?,enabled=? WHERE id=?`,
		s.Name, s.Type, s.Location, s.IncludeKeywords, s.ExcludeKeywords, s.TargetMode, boolInt(s.Enabled), s.ID)
	if err != nil {
		return err
	}
	d.Exec(`DELETE FROM source_targets WHERE source_id=?`, s.ID)
	if s.TargetMode == "selected" {
		for _, t := range s.Targets {
			d.Exec(`INSERT OR IGNORE INTO source_targets(source_id,target_channel_id) VALUES(?,?)`, s.ID, t)
		}
	}
	return nil
}

func (d *DB) DeleteSource(id int64) error {
	_, err := d.Exec(`DELETE FROM sources WHERE id=?`, id)
	return err
}

func (d *DB) GetSource(id int64) (*Source, error) {
	row := d.QueryRow(`SELECT id,name,type,location,include_keywords,exclude_keywords,target_mode,enabled,created_at FROM sources WHERE id=?`, id)
	s := &Source{}
	var enabled int
	var created string
	var inc, exc sql.NullString
	if err := row.Scan(&s.ID, &s.Name, &s.Type, &s.Location, &inc, &exc, &s.TargetMode, &enabled, &created); err != nil {
		return nil, err
	}
	s.IncludeKeywords = inc.String
	s.ExcludeKeywords = exc.String
	s.Enabled = enabled == 1
	s.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
	if s.CreatedAt.IsZero() {
		s.CreatedAt, _ = time.Parse(time.RFC3339, created)
	}
	// targets
	rows, _ := d.Query(`SELECT target_channel_id FROM source_targets WHERE source_id=?`, id)
	defer rows.Close()
	for rows.Next() {
		var tid int64
		rows.Scan(&tid)
		s.Targets = append(s.Targets, tid)
	}
	return s, nil
}

func (d *DB) ListSources() ([]Source, error) {
	rows, err := d.Query(`SELECT id,name,type,location,include_keywords,exclude_keywords,target_mode,enabled,created_at FROM sources ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Source
	for rows.Next() {
		s := Source{}
		var enabled int
		var created string
		var inc, exc sql.NullString
		if err := rows.Scan(&s.ID, &s.Name, &s.Type, &s.Location, &inc, &exc, &s.TargetMode, &enabled, &created); err != nil {
			return nil, err
		}
		s.IncludeKeywords = inc.String
		s.ExcludeKeywords = exc.String
		s.Enabled = enabled == 1
		s.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		if s.CreatedAt.IsZero() {
			s.CreatedAt, _ = time.Parse(time.RFC3339, created)
		}
		// targets
		trows, _ := d.Query(`SELECT target_channel_id FROM source_targets WHERE source_id=?`, s.ID)
		for trows.Next() {
			var tid int64
			trows.Scan(&tid)
			s.Targets = append(s.Targets, tid)
		}
		trows.Close()
		out = append(out, s)
	}
	return out, nil
}

func (d *DB) ListEnabledSources() ([]Source, error) {
	all, err := d.ListSources()
	if err != nil {
		return nil, err
	}
	var out []Source
	for _, s := range all {
		if s.Enabled {
			out = append(out, s)
		}
	}
	return out, nil
}

// targets eligible for a source
func (d *DB) TargetsForSource(s Source, allTargets []TargetChannel) []int64 {
	if s.TargetMode == "all" {
		ids := make([]int64, 0, len(allTargets))
		for _, t := range allTargets {
			ids = append(ids, t.ID)
		}
		return ids
	}
	return s.Targets
}

// ---- Items ----

type RawItem struct {
	Title       string
	Content     string
	URL         string
	PublishedAt *time.Time
}

type Item struct {
	ID          int64
	SourceID    int64
	Title       string
	Content     string
	URL         string
	Hash        string
	Media       string
	PublishedAt *time.Time
	CollectedAt time.Time
}

func (d *DB) InsertItem(it Item) (int64, bool, error) {
	// returns id, inserted
	res, err := d.Exec(`INSERT OR IGNORE INTO items(source_id,title,content,url,hash,media,published_at,collected_at) VALUES(?,?,?,?,?,?,?,?)`,
		it.SourceID, it.Title, it.Content, it.URL, it.Hash, it.Media, timePtr(it.PublishedAt), it.CollectedAt)
	if err != nil {
		return 0, false, err
	}
	n, _ := res.RowsAffected()
	id, _ := res.LastInsertId()
	if n == 0 {
		// existing; fetch id
		row := d.QueryRow(`SELECT id FROM items WHERE hash=?`, it.Hash)
		row.Scan(&id)
		return id, false, nil
	}
	return id, true, nil
}

func (d *DB) CreateItemPosts(itemID int64, targetIDs []int64) {
	for _, tid := range targetIDs {
		d.Exec(`INSERT OR IGNORE INTO item_posts(item_id,target_channel_id,status) VALUES(?,?, 'pending')`, itemID, tid)
	}
}

type PendingPost struct {
	ItemID    int64
	TargetID  int64
	Title     string
	Content   string
	URL       string
	Media     string
	BotToken  string
	ChannelID string
}

func (d *DB) ListPendingPosts(limit int) ([]PendingPost, error) {
	rows, err := d.Query(`
		SELECT ip.item_id, ip.target_channel_id, i.title, i.content, i.url, i.media, tc.bot_token, tc.channel_id
		FROM item_posts ip
		JOIN items i ON i.id=ip.item_id
		JOIN target_channels tc ON tc.id=ip.target_channel_id
		WHERE ip.status='pending'
		ORDER BY ip.item_id
		LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PendingPost
	for rows.Next() {
		p := PendingPost{}
		if err := rows.Scan(&p.ItemID, &p.TargetID, &p.Title, &p.Content, &p.URL, &p.Media, &p.BotToken, &p.ChannelID); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

type PostStatus struct {
	ItemID    int64
	TargetID  int64
	ItemTitle string
	TargetName string
	Status    string
	Error     string
	PostedAt  *time.Time
}

func (d *DB) ListPosts(limit int) ([]PostStatus, error) {
	q := `SELECT ip.item_id, ip.target_channel_id, i.title, tc.name, ip.status, COALESCE(ip.error,''), ip.posted_at
		FROM item_posts ip
		JOIN items i ON i.id=ip.item_id
		JOIN target_channels tc ON tc.id=ip.target_channel_id
		ORDER BY ip.item_id DESC`
	if limit > 0 {
		q += " LIMIT ?"
	}
	var rows *sql.Rows
	var err error
	if limit > 0 {
		rows, err = d.Query(q, limit)
	} else {
		rows, err = d.Query(q)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PostStatus
	for rows.Next() {
		p := PostStatus{}
		var posted sql.NullString
		if err := rows.Scan(&p.ItemID, &p.TargetID, &p.ItemTitle, &p.TargetName, &p.Status, &p.Error, &posted); err != nil {
			return nil, err
		}
		if posted.Valid {
			t, _ := time.Parse("2006-01-02 15:04:05", posted.String)
			if t.IsZero() {
				t, _ = time.Parse(time.RFC3339, posted.String)
			}
			p.PostedAt = &t
		}
		out = append(out, p)
	}
	return out, nil
}

func (d *DB) ResetFailedPosts() (int64, error) {
	res, err := d.Exec(`UPDATE item_posts SET status='pending', error=NULL WHERE status='failed'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Backfill pending posts for a target channel based on existing items
// whose sources are eligible for this target.
func (d *DB) BackfillTarget(targetID int64) error {
	_, err := d.Exec(`
		INSERT OR IGNORE INTO item_posts(item_id, target_channel_id, status)
		SELECT i.id, ?, 'pending'
		FROM items i
		JOIN sources s ON s.id = i.source_id
		WHERE s.enabled = 1 AND (
			s.target_mode = 'all'
			OR EXISTS (SELECT 1 FROM source_targets st WHERE st.source_id = s.id AND st.target_channel_id = ?)
		)
	`, targetID, targetID)
	return err
}

// Backfill pending posts for all targets eligible for a source.
func (d *DB) BackfillSource(sourceID int64) error {
	s, err := d.GetSource(sourceID)
	if err != nil {
		return err
	}
	targets, err := d.ListTargets()
	if err != nil {
		return err
	}
	eligible := d.TargetsForSource(*s, targets)
	for _, tid := range eligible {
		_, err := d.Exec(`
			INSERT OR IGNORE INTO item_posts(item_id, target_channel_id, status)
			SELECT i.id, ?, 'pending'
			FROM items i
			WHERE i.source_id = ?
		`, tid, sourceID)
		if err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) MarkPost(itemID, targetID int64, status, errMsg string) {
	if status == "posted" {
		d.Exec(`UPDATE item_posts SET status=?, posted_at=?, error=NULL WHERE item_id=? AND target_channel_id=?`, status, time.Now(), itemID, targetID)
	} else {
		d.Exec(`UPDATE item_posts SET status=?, error=? WHERE item_id=? AND target_channel_id=?`, status, errMsg, itemID, targetID)
	}
}

func (d *DB) ListAllItems() ([]Item, error) {
	return d.listItems(0)
}

func (d *DB) ListRecentItems(limit int) ([]Item, error) {
	return d.listItems(limit)
}

func (d *DB) listItems(limit int) ([]Item, error) {
	var rows *sql.Rows
	var err error
	if limit > 0 {
		rows, err = d.Query(`SELECT id,source_id,title,content,url,media,hash,published_at,collected_at FROM items ORDER BY id DESC LIMIT ?`, limit)
	} else {
		rows, err = d.Query(`SELECT id,source_id,title,content,url,media,hash,published_at,collected_at FROM items ORDER BY id DESC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Item
	for rows.Next() {
		it := Item{}
		var pub sql.NullString
		var created string
		if err := rows.Scan(&it.ID, &it.SourceID, &it.Title, &it.Content, &it.URL, &it.Media, &it.Hash, &pub, &created); err != nil {
			return nil, err
		}
		if pub.Valid {
			t, _ := time.Parse("2006-01-02 15:04:05", pub.String)
			if t.IsZero() {
				t, _ = time.Parse(time.RFC3339, pub.String)
			}
			it.PublishedAt = &t
		}
		it.CollectedAt, _ = time.Parse("2006-01-02 15:04:05", created)
		if it.CollectedAt.IsZero() {
			it.CollectedAt, _ = time.Parse(time.RFC3339, created)
		}
		out = append(out, it)
	}
	return out, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func timePtr(t *time.Time) interface{} {
	if t == nil {
		return nil
	}
	return *t
}
