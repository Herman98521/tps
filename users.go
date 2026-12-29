package main

// User system + user-uploaded resources + points (2026-12-29).
//
// Model (reference: the "我来分享" share form + resource cards with a
// points tag the user showed):
//   - Anyone with the app password can register a TPS account
//     (username + password). The APP_PASSWORD session itself is the
//     admin/owner: it manages point rules and users, and never pays.
//   - On a scene detail page a logged-in user shares a resource:
//     title, link (magnet/ed2k/http), size, resolution, source,
//     subtitle language/type, note, hide-link switch, price.
//   - Points (owner's rules): register 500, daily check-in 50,
//     upload 10, view/download 10; of a user-resource payment the
//     uploader gets 90% and the site keeps a 10% fee (accumulated
//     in settings points_site_fees). Amounts stay admin-adjustable
//     in settings; every movement is written to points_ledger.
//     Uploading the same link twice to the same scene earns
//     nothing the second time. The owner (app-password session)
//     is automatically the highest level (钻石) and unlocks /
//     views / downloads any resource for free, even when also
//     logged in to a registered user account. The owner manages
//     users (gift points, grant/revoke VIP, disable/delete users,
//     delete any uploaded resource); VIP users unlock/download
//     free while VIP is active; users delete their own uploads.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const usersDDL = `
CREATE TABLE IF NOT EXISTS users(id BIGSERIAL PRIMARY KEY, username TEXT NOT NULL UNIQUE, pass_hash TEXT NOT NULL, points BIGINT NOT NULL DEFAULT 0, disabled BOOLEAN NOT NULL DEFAULT FALSE, created BIGINT NOT NULL DEFAULT 0, last_login BIGINT NOT NULL DEFAULT 0, last_checkin BIGINT NOT NULL DEFAULT 0);
ALTER TABLE users ADD COLUMN IF NOT EXISTS last_checkin BIGINT NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS checkin_streak BIGINT NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS invite_code TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS invited_by BIGINT NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS vip_until BIGINT NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX IF NOT EXISTS users_invite_code_idx ON users(invite_code) WHERE invite_code<>'';
CREATE TABLE IF NOT EXISTS resource_reports(user_id BIGINT NOT NULL, resource_id BIGINT NOT NULL, reason TEXT NOT NULL DEFAULT '', created BIGINT NOT NULL DEFAULT 0, PRIMARY KEY(user_id,resource_id));
CREATE TABLE IF NOT EXISTS resource_likes(user_id BIGINT NOT NULL, resource_id BIGINT NOT NULL, created BIGINT NOT NULL DEFAULT 0, PRIMARY KEY(user_id,resource_id));
CREATE TABLE IF NOT EXISTS resource_favorites(user_id BIGINT NOT NULL, resource_id BIGINT NOT NULL, created BIGINT NOT NULL DEFAULT 0, PRIMARY KEY(user_id,resource_id));
CREATE TABLE IF NOT EXISTS user_sessions(token_hash TEXT PRIMARY KEY, user_id BIGINT NOT NULL, created BIGINT NOT NULL DEFAULT 0, expires BIGINT NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS user_resources(id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL, scene_slug TEXT NOT NULL, scene_id TEXT NOT NULL DEFAULT '', scene_title TEXT NOT NULL DEFAULT '', scene_site TEXT NOT NULL DEFAULT '', scene_date TEXT NOT NULL DEFAULT '', scene_code TEXT NOT NULL DEFAULT '', title TEXT NOT NULL, link TEXT NOT NULL, link_type TEXT NOT NULL DEFAULT 'magnet', size_text TEXT NOT NULL DEFAULT '', size_bytes BIGINT NOT NULL DEFAULT 0, resolution TEXT NOT NULL DEFAULT '', source TEXT NOT NULL DEFAULT '', sub_lang TEXT NOT NULL DEFAULT '', sub_type TEXT NOT NULL DEFAULT '', note TEXT NOT NULL DEFAULT '', hidden BOOLEAN NOT NULL DEFAULT TRUE, price BIGINT NOT NULL DEFAULT 0, unlocks BIGINT NOT NULL DEFAULT 0, created BIGINT NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS user_resources_scene_idx ON user_resources(scene_slug);
CREATE TABLE IF NOT EXISTS resource_unlocks(user_id BIGINT NOT NULL, resource_id BIGINT NOT NULL, created BIGINT NOT NULL DEFAULT 0, PRIMARY KEY(user_id,resource_id));
CREATE TABLE IF NOT EXISTS points_ledger(id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL, delta BIGINT NOT NULL, balance BIGINT NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT '', ref_id BIGINT NOT NULL DEFAULT 0, created BIGINT NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS points_ledger_user_idx ON points_ledger(user_id,id DESC);`

// ---------- points rules (admin-adjustable settings) ----------

type pointsConfig struct {
	RegisterBonus int64 `json:"register_bonus"`
	UploadReward  int64 `json:"upload_reward"`
	ViewCost      int64 `json:"view_cost"`
	DownloadCost  int64 `json:"download_cost"`
	DailyBonus    int64 `json:"daily_bonus"`   // 每日签到
	FeePercent    int64 `json:"fee_percent"`   // 站长手续费 %
	CheckinStep   int64 `json:"checkin_step"`  // 连续签到逐日递增
	CheckinCap    int64 `json:"checkin_cap"`   // 连续签到封顶
	ReportReward  int64 `json:"report_reward"` // 举报失效奖励
	InviteReward  int64 `json:"invite_reward"` // 邀请注册奖励
}

var pointsDefaults = pointsConfig{
	RegisterBonus: 500, UploadReward: 10, ViewCost: 10,
	DownloadCost: 10, DailyBonus: 50, FeePercent: 10,
	CheckinStep: 10, CheckinCap: 100, ReportReward: 5, InviteReward: 100,
}

func pointsSetting(key string, def int64) int64 {
	v := strings.TrimSpace(getSetting(key, ""))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return def
	}
	return n
}

func loadPointsConfig() pointsConfig {
	d := pointsDefaults
	cfg := pointsConfig{
		RegisterBonus: pointsSetting("points_register", d.RegisterBonus),
		UploadReward:  pointsSetting("points_upload", d.UploadReward),
		ViewCost:      pointsSetting("points_view", d.ViewCost),
		DownloadCost:  pointsSetting("points_download", d.DownloadCost),
		DailyBonus:    pointsSetting("points_daily", d.DailyBonus),
		FeePercent:    pointsSetting("points_fee_percent", d.FeePercent),
		CheckinStep:   pointsSetting("points_checkin_step", d.CheckinStep),
		CheckinCap:    pointsSetting("points_checkin_cap", d.CheckinCap),
		ReportReward:  pointsSetting("points_report", d.ReportReward),
		InviteReward:  pointsSetting("points_invite", d.InviteReward),
	}
	if cfg.FeePercent > 100 {
		cfg.FeePercent = 100
	}
	return cfg
}

// splitPoints divides a user-resource payment: uploader share and
// site fee (default 90% / 10%; 10 points -> 9 + 1).
func splitPoints(amount, feePercent int64) (ownerShare, fee int64) {
	if amount <= 0 {
		return 0, 0
	}
	if feePercent < 0 {
		feePercent = 0
	}
	if feePercent > 100 {
		feePercent = 100
	}
	fee = amount * feePercent / 100
	return amount - fee, fee
}

// addSiteFeeTx accumulates the owner's fee pool in settings.
func addSiteFeeTx(ctx context.Context, tx pgx.Tx, fee int64) error {
	if fee == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, `
INSERT INTO settings(k,v) VALUES('points_site_fees',$1)
ON CONFLICT(k) DO UPDATE SET v=(settings.v::bigint+EXCLUDED.v::bigint)::text`,
		strconv.FormatInt(fee, 10))
	return err
}

func siteFeesTotal() int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(getSetting("points_site_fees", "0")), 10, 64)
	return n
}

// checkinReward: day1 = DailyBonus (50), +Step (10) per
// consecutive day, capped at Cap (100). Streak resets on a miss.
func checkinReward(cfg pointsConfig, streak int64) int64 {
	if streak < 1 {
		streak = 1
	}
	r := cfg.DailyBonus + (streak-1)*cfg.CheckinStep
	if cfg.CheckinCap > 0 && r > cfg.CheckinCap {
		r = cfg.CheckinCap
	}
	return r
}

// adminLevel is the highest level; the owner gets it automatically
// regardless of points.
const adminLevel = "钻石"

// applyAdminLevel marks an account as the owner: highest level.
func applyAdminLevel(u *userAccount, admin bool) {
	if u != nil && admin {
		u.Level = adminLevel
		u.IsAdmin = true
	}
}

// levelTitle: points level shown next to the username.
func levelTitle(points int64) string {
	switch {
	case points >= 10000:
		return "钻石"
	case points >= 6000:
		return "铂金"
	case points >= 3000:
		return "黄金"
	case points >= 1000:
		return "白银"
	case points >= 500:
		return "青铜"
	default:
		return "新手"
	}
}

func newInviteCode() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return strings.ToUpper(hex.EncodeToString(b))
}

// ensureInviteCode lazily assigns a code to older accounts.
func ensureInviteCode(u *userAccount) string {
	if u == nil || pool == nil {
		return ""
	}
	if u.InviteCode != "" {
		return u.InviteCode
	}
	for i := 0; i < 5; i++ {
		code := newInviteCode()
		if _, err := pool.Exec(context.Background(),
			`UPDATE users SET invite_code=$2 WHERE id=$1 AND invite_code=''`, u.ID, code); err == nil {
			u.InviteCode = code
			return code
		}
	}
	return ""
}

// parsePointsSetting validates one admin-submitted amount.
func parsePointsSetting(v string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n < 0 || n > 100000 {
		return 0, fmt.Errorf("积分只能填 0-100000 的整数")
	}
	return n, nil
}

// ---------- password hashing (PBKDF2-HMAC-SHA256, stdlib only) ----------

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	var dk []byte
	for block := 1; len(dk) < keyLen; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		mac.Write([]byte{byte(block >> 24), byte(block >> 16), byte(block >> 8), byte(block)})
		u := mac.Sum(nil)
		t := append([]byte{}, u...)
		for i := 1; i < iter; i++ {
			mac = hmac.New(sha256.New, password)
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

const passwordIter = 120000

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk := pbkdf2SHA256([]byte(password), salt, passwordIter, 32)
	return fmt.Sprintf("pbkdf2$%d$%s$%s", passwordIter,
		hex.EncodeToString(salt), hex.EncodeToString(dk)), nil
}

func verifyPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false
	}
	iter, err := strconv.Atoi(parts[1])
	if err != nil || iter < 1 || iter > 1000000 {
		return false
	}
	salt, err1 := hex.DecodeString(parts[2])
	want, err2 := hex.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got := pbkdf2SHA256([]byte(password), salt, iter, len(want))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ---------- users / sessions ----------

type userAccount struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	Points      int64  `json:"points"`
	Disabled    bool   `json:"disabled,omitempty"`
	Created     int64  `json:"created,omitempty"`
	Uploads     int64  `json:"uploads,omitempty"`
	Unlocks     int64  `json:"unlocks,omitempty"` // 被查看次数（排行榜）
	LastCheckin int64  `json:"-"`
	Level       string `json:"level,omitempty"`
	IsAdmin     bool   `json:"is_admin,omitempty"`  // 站长：最高等级、解锁免积分
	VipUntil    int64  `json:"vip_until,omitempty"` // VIP 到期时间（unix 秒，0=无）
	IsVip       bool   `json:"is_vip,omitempty"`    // VIP 有效期内解锁/下载免积分
	InviteCode  string `json:"invite_code,omitempty"`
	Invites     int64  `json:"invites,omitempty"`
	Streak      int64  `json:"checkin_streak,omitempty"`
}

var usernameRe = regexp.MustCompile(`^[\p{L}\p{N}_\-]{2,24}$`)

func validateCredentials(username, password string) error {
	if !usernameRe.MatchString(strings.TrimSpace(username)) {
		return fmt.Errorf("用户名 2-24 个字，只能用中文/字母/数字/_/-")
	}
	if len([]rune(password)) < 6 || len([]rune(password)) > 64 {
		return fmt.Errorf("密码 6-64 位")
	}
	return nil
}

func newSessionToken() (raw, hash string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	raw = hex.EncodeToString(b)
	sum := sha256.Sum256([]byte(raw))
	return raw, hex.EncodeToString(sum[:]), nil
}

func setUserCookie(w http.ResponseWriter, raw string) {
	http.SetCookie(w, &http.Cookie{Name: "tps_user", Value: raw, Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 30 * 24 * 3600})
}

func clearUserCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: "tps_user", Value: "", Path: "/",
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: -1})
}

// currentUser resolves the tps_user cookie; nil when not logged in.
func currentUser(r *http.Request) *userAccount {
	c, err := r.Cookie("tps_user")
	if err != nil || c.Value == "" || pool == nil {
		return nil
	}
	sum := sha256.Sum256([]byte(c.Value))
	var u userAccount
	err = pool.QueryRow(context.Background(), `
SELECT u.id,u.username,u.points,u.disabled,u.created,u.last_checkin,u.checkin_streak,u.invite_code,u.vip_until FROM user_sessions s
JOIN users u ON u.id=s.user_id
WHERE s.token_hash=$1 AND s.expires>$2`, hex.EncodeToString(sum[:]), time.Now().Unix()).
		Scan(&u.ID, &u.Username, &u.Points, &u.Disabled, &u.Created, &u.LastCheckin, &u.Streak, &u.InviteCode, &u.VipUntil)
	if err != nil || u.Disabled {
		return nil
	}
	u.Level = levelTitle(u.Points)
	u.IsVip = isVIPAt(u.VipUntil, time.Now().Unix())
	return &u
}

// isAdmin: the APP_PASSWORD session is the owner/admin. With no app
// password set the whole instance is open, so everyone is admin.
func isAdmin(r *http.Request) bool {
	return authed(r)
}

// vipPermanentUntil is the expiry stored for permanent VIP (2100-01-01).
const vipPermanentUntil = 4102444800

func isVIPAt(vipUntil, now int64) bool { return vipUntil > now }

// grantVIPUntil computes the new expiry when the owner gifts VIP:
// days>0 extends from max(now, current), days=-1 permanent,
// days=0 revokes.
func grantVIPUntil(now, current, days int64) (int64, error) {
	switch {
	case days == 0:
		return 0, nil
	case days == -1:
		return vipPermanentUntil, nil
	case days > 0 && days <= 36500:
		base := now
		if current > base && current < vipPermanentUntil {
			base = current
		}
		if current >= vipPermanentUntil {
			return vipPermanentUntil, nil
		}
		return base + days*24*3600, nil
	}
	return 0, fmt.Errorf("VIP 天数只能填正整数（天）、-1（永久）或 0（取消）")
}

// deleteUserResourceTx removes one uploaded resource and its
// unlock/like/favorite/report rows.
func deleteUserResourceTx(ctx context.Context, tx pgx.Tx, id int64) error {
	for _, t := range []string{"resource_unlocks", "resource_reports", "resource_likes", "resource_favorites"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+t+` WHERE resource_id=$1`, id); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `DELETE FROM user_resources WHERE id=$1`, id)
	return err
}

func startUserSession(w http.ResponseWriter, userID int64) error {
	raw, hash, err := newSessionToken()
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if _, err := pool.Exec(context.Background(),
		`INSERT INTO user_sessions(token_hash,user_id,created,expires) VALUES($1,$2,$3,$4)`,
		hash, userID, now, now+30*24*3600); err != nil {
		return err
	}
	setUserCookie(w, raw)
	return nil
}

// addPointsTx moves points inside a transaction and writes the
// ledger row. A negative delta that would overdraw fails.
func addPointsTx(ctx context.Context, tx pgx.Tx, userID, delta int64, reason string, refID int64) (int64, error) {
	var balance int64
	err := tx.QueryRow(ctx, `UPDATE users SET points=points+$2 WHERE id=$1 AND points+$2>=0 RETURNING points`,
		userID, delta).Scan(&balance)
	if err == pgx.ErrNoRows {
		return 0, fmt.Errorf("积分不足")
	}
	if err != nil {
		return 0, err
	}
	if delta != 0 {
		if _, err := tx.Exec(ctx,
			`INSERT INTO points_ledger(user_id,delta,balance,reason,ref_id,created) VALUES($1,$2,$3,$4,$5,$6)`,
			userID, delta, balance, reason, refID, time.Now().Unix()); err != nil {
			return 0, err
		}
	}
	return balance, nil
}

// forceAddPointsTx is addPointsTx without the overdraw guard, for
// clawing back an uploader share when a paid download fails.
func forceAddPointsTx(ctx context.Context, tx pgx.Tx, userID, delta int64, reason string, refID int64) error {
	var balance int64
	if err := tx.QueryRow(ctx, `UPDATE users SET points=points+$2 WHERE id=$1 RETURNING points`,
		userID, delta).Scan(&balance); err != nil {
		return err
	}
	if delta != 0 {
		_, err := tx.Exec(ctx,
			`INSERT INTO points_ledger(user_id,delta,balance,reason,ref_id,created) VALUES($1,$2,$3,$4,$5,$6)`,
			userID, delta, balance, reason, refID, time.Now().Unix())
		return err
	}
	return nil
}

func checkedInToday(u *userAccount) bool {
	return u != nil && u.LastCheckin > 0 &&
		time.Unix(u.LastCheckin, 0).Format("2006-01-02") == time.Now().Format("2006-01-02")
}

// ---------- user-uploaded resources ----------

type userResource struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	Username   string `json:"username"`
	SceneSlug  string `json:"scene_slug"`
	Title      string `json:"title"`
	Link       string `json:"link,omitempty"` // empty while locked
	LinkType   string `json:"link_type"`
	SizeText   string `json:"size_text,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	Source     string `json:"source,omitempty"`
	SubLang    string `json:"sub_lang,omitempty"`
	SubType    string `json:"sub_type,omitempty"`
	Note       string `json:"note,omitempty"`
	Hidden     bool   `json:"hidden"`
	Price      int64  `json:"price"`
	Unlocks    int64  `json:"unlocks"`
	Unlocked   bool   `json:"unlocked"`
	Mine       bool   `json:"mine,omitempty"`
	Created    int64  `json:"created"`
	OwnerLevel string `json:"owner_level,omitempty"`
	OwnerVip   bool   `json:"owner_vip,omitempty"`
	Likes      int64  `json:"likes"` // 小火苗计数
	Liked      bool   `json:"liked,omitempty"`
	Favorited  bool   `json:"favorited,omitempty"`
	Reports    int64  `json:"reports,omitempty"`
	Reported   bool   `json:"reported,omitempty"`
	SceneTitle string `json:"scene_title,omitempty"`
}

var (
	userResolutions = map[string]bool{"": true, "480P": true, "720P": true, "1080P": true, "2K": true, "4K": true, "8K": true}
	userSources     = map[string]bool{"": true, "蓝光原盘/ISO": true, "蓝光原盘/REMUX": true, "BDRip/BluRayEncode": true, "WEB-DL/WEBRip": true, "HDTV/HDTVRip": true, "其他": true}
	userSubLangs    = map[string]bool{"": true, "生肉": true, "简中": true, "繁中": true, "简日双语": true, "繁日双语": true, "简英双语": true, "中字": true, "其他": true}
	userSubTypes    = map[string]bool{"": true, "外挂": true, "内封": true, "内嵌": true}
	ed2kRe          = regexp.MustCompile(`(?i)^ed2k://\|file\|`)
)

// classifyUserLink validates a shared link and names its type.
func classifyUserLink(link string) (string, error) {
	link = strings.TrimSpace(link)
	switch {
	case magnetHash(link) != "":
		return "magnet", nil
	case ed2kRe.MatchString(link):
		return "ed2k", nil
	case strings.HasPrefix(strings.ToLower(link), "http://") ||
		strings.HasPrefix(strings.ToLower(link), "https://"):
		return "http", nil
	}
	return "", fmt.Errorf("分享链接要填完整的磁力 / ED2K / http 链接")
}

// normalizeUserResource validates the share form (我来分享) and
// fills derived fields. Viewing a hidden link costs a fixed
// cfg.ViewCost (10) points — the uploader cannot set the price.
func normalizeUserResource(in *userResource, cfg pointsConfig) error {
	in.Title = strings.TrimSpace(in.Title)
	in.Link = strings.TrimSpace(in.Link)
	if in.Title == "" || len([]rune(in.Title)) > 300 {
		return fmt.Errorf("标题必填（300 字内）")
	}
	lt, err := classifyUserLink(in.Link)
	if err != nil {
		return err
	}
	in.LinkType = lt
	if !userResolutions[in.Resolution] {
		return fmt.Errorf("分辨率只能选 480P/720P/1080P/2K/4K/8K")
	}
	if !userSources[in.Source] {
		return fmt.Errorf("来源不在可选列表里")
	}
	if !userSubLangs[in.SubLang] {
		return fmt.Errorf("字幕语言不在可选列表里")
	}
	if !userSubTypes[in.SubType] {
		return fmt.Errorf("字幕种类只能选外挂/内封/内嵌")
	}
	if len([]rune(in.Note)) > 500 || len([]rune(in.SizeText)) > 40 {
		return fmt.Errorf("备注 500 字内、大小 40 字内")
	}
	if in.SizeBytes == 0 && in.SizeText != "" {
		in.SizeBytes = parseSize(in.SizeText)
	}
	if in.Hidden {
		in.Price = cfg.ViewCost
	} else {
		in.Price = 0 // open links are free to view
	}
	return nil
}

// canSeeLink: open, own, admin, or already unlocked.
func canSeeLink(res userResource, viewer *userAccount, admin bool) bool {
	if !res.Hidden || admin {
		return true
	}
	if viewer == nil {
		return false
	}
	return res.Mine || res.Unlocked
}

// free = viewer unlocks without points (owner or VIP).
func listUserResources(sceneSlug string, viewer *userAccount, admin, free bool) []userResource {
	out := []userResource{}
	if pool == nil || sceneSlug == "" {
		return out
	}
	viewerID := int64(0)
	if viewer != nil {
		viewerID = viewer.ID
	}
	rows, err := pool.Query(context.Background(), `
SELECT r.id,r.user_id,u.username,r.scene_slug,r.title,r.link,r.link_type,
 r.size_text,r.size_bytes,r.resolution,r.source,r.sub_lang,r.sub_type,
 r.note,r.hidden,r.price,r.unlocks,r.created,
 EXISTS(SELECT 1 FROM resource_unlocks x WHERE x.resource_id=r.id AND x.user_id=$2),
 u.points,u.vip_until,
 (SELECT COUNT(*) FROM resource_likes l WHERE l.resource_id=r.id),
 EXISTS(SELECT 1 FROM resource_likes l WHERE l.resource_id=r.id AND l.user_id=$2),
 EXISTS(SELECT 1 FROM resource_favorites f WHERE f.resource_id=r.id AND f.user_id=$2),
 (SELECT COUNT(*) FROM resource_reports rp WHERE rp.resource_id=r.id),
 EXISTS(SELECT 1 FROM resource_reports rp WHERE rp.resource_id=r.id AND rp.user_id=$2),
 r.scene_title
FROM user_resources r JOIN users u ON u.id=r.user_id
WHERE r.scene_slug=$1 ORDER BY r.created DESC`, sceneSlug, viewerID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var r userResource
		var ownerPoints, ownerVipUntil int64
		if rows.Scan(&r.ID, &r.UserID, &r.Username, &r.SceneSlug, &r.Title,
			&r.Link, &r.LinkType, &r.SizeText, &r.SizeBytes, &r.Resolution,
			&r.Source, &r.SubLang, &r.SubType, &r.Note, &r.Hidden, &r.Price,
			&r.Unlocks, &r.Created, &r.Unlocked, &ownerPoints, &ownerVipUntil, &r.Likes,
			&r.Liked, &r.Favorited, &r.Reports, &r.Reported, &r.SceneTitle) != nil {
			continue
		}
		r.OwnerLevel = levelTitle(ownerPoints)
		r.OwnerVip = isVIPAt(ownerVipUntil, time.Now().Unix())
		r.Mine = viewer != nil && viewer.ID == r.UserID
		if admin && r.Mine {
			r.OwnerLevel = adminLevel // 站长自己的分享显示最高等级
		}
		if r.Hidden {
			r.Price = loadPointsConfig().ViewCost // fixed view cost
		}
		if free {
			r.Price = 0 // 站长/VIP 解锁任何资源不需要积分
		}
		if !canSeeLink(r, viewer, free) {
			r.Link = ""
		}
		out = append(out, r)
	}
	return out
}

// ---------- handlers (/api/auth/*, /api/user/*, /api/admin/*) ----------

func authHandler(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/api/auth/me" && r.Method == "GET":
		u := currentUser(r)
		admin := isAdmin(r)
		applyAdminLevel(u, admin)
		resp := map[string]any{"admin": admin, "admin_level": adminLevel,
			"admin_free_unlock": admin, "points_config": loadPointsConfig(),
			"checked_in_today": checkedInToday(u)}
		if u != nil {
			resp["user"] = u
		}
		sendJSON(w, 200, resp)
	case path == "/api/auth/register" && r.Method == "POST":
		var d struct {
			Username   string `json:"username"`
			Password   string `json:"password"`
			InviteCode string `json:"invite_code"`
		}
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		d.Username = strings.TrimSpace(d.Username)
		if err := validateCredentials(d.Username, d.Password); err != nil {
			sendErr(w, err)
			return
		}
		hash, err := hashPassword(d.Password)
		if err != nil {
			sendErr(w, err)
			return
		}
		cfg := loadPointsConfig()
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		// Invite: a valid code credits the inviter (not self).
		var inviterID int64
		if code := strings.ToUpper(strings.TrimSpace(d.InviteCode)); code != "" {
			_ = tx.QueryRow(ctx,
				`SELECT id FROM users WHERE invite_code=$1 AND NOT disabled`, code).Scan(&inviterID)
		}
		var id int64
		now := time.Now().Unix()
		err = tx.QueryRow(ctx,
			`INSERT INTO users(username,pass_hash,points,created,last_login,invite_code,invited_by) VALUES($1,$2,0,$3,$3,$4,$5) RETURNING id`,
			d.Username, hash, now, newInviteCode(), inviterID).Scan(&id)
		if err != nil {
			sendErr(w, fmt.Errorf("用户名已被注册，换一个"))
			return
		}
		balance, err := addPointsTx(ctx, tx, id, cfg.RegisterBonus, "注册奖励", 0)
		if err != nil {
			sendErr(w, err)
			return
		}
		if inviterID > 0 && cfg.InviteReward > 0 {
			if _, err := addPointsTx(ctx, tx, inviterID, cfg.InviteReward, "邀请注册奖励", id); err != nil {
				sendErr(w, err)
				return
			}
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		if err := startUserSession(w, id); err != nil {
			sendErr(w, err)
			return
		}
		logInfo("用户注册: %s", d.Username)
		newUser := userAccount{ID: id, Username: d.Username, Points: balance, Created: now, Level: levelTitle(balance)}
		applyAdminLevel(&newUser, isAdmin(r))
		sendJSON(w, 200, map[string]any{"ok": true, "user": newUser})
	case path == "/api/auth/login" && r.Method == "POST":
		var d struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		var u userAccount
		var hash string
		var lastLogin int64
		_ = lastLogin
		err := pool.QueryRow(context.Background(),
			`SELECT id,username,pass_hash,points,disabled,created,last_login,last_checkin,vip_until FROM users WHERE username=$1`,
			strings.TrimSpace(d.Username)).Scan(&u.ID, &u.Username, &hash, &u.Points, &u.Disabled, &u.Created, &lastLogin, &u.LastCheckin, &u.VipUntil)
		if err != nil || !verifyPassword(d.Password, hash) {
			sendJSON(w, 401, map[string]any{"error": "用户名或密码不对"})
			return
		}
		if u.Disabled {
			sendJSON(w, 403, map[string]any{"error": "账号已被停用，联系站长"})
			return
		}
		now := time.Now()
		_, _ = pool.Exec(context.Background(), `UPDATE users SET last_login=$2 WHERE id=$1`, u.ID, now.Unix())
		if err := startUserSession(w, u.ID); err != nil {
			sendErr(w, err)
			return
		}
		u.Level = levelTitle(u.Points)
		u.IsVip = isVIPAt(u.VipUntil, time.Now().Unix())
		applyAdminLevel(&u, isAdmin(r))
		sendJSON(w, 200, map[string]any{"ok": true, "user": u})
	case path == "/api/auth/logout" && r.Method == "POST":
		if c, err := r.Cookie("tps_user"); err == nil && c.Value != "" {
			sum := sha256.Sum256([]byte(c.Value))
			_, _ = pool.Exec(context.Background(),
				`DELETE FROM user_sessions WHERE token_hash=$1`, hex.EncodeToString(sum[:]))
		}
		clearUserCookie(w)
		sendJSON(w, 200, map[string]any{"ok": true})
	default:
		sendJSON(w, 404, map[string]any{"error": "not found"})
	}
}

func userHandler(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	viewer := currentUser(r)
	admin := isAdmin(r)
	// Owner (app-password session) is highest level and unlocks
	// any resource for free, even when also logged in to a
	// registered user account. VIP users also unlock free.
	ownerFree := admin || (viewer != nil && viewer.IsVip)
	applyAdminLevel(viewer, admin)
	switch {
	case path == "/api/user/checkin" && r.Method == "POST":
		if viewer == nil {
			sendJSON(w, 401, map[string]any{"error": "先注册/登录用户账号再签到"})
			return
		}
		cfg := loadPointsConfig()
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		var last, streak int64
		if err := tx.QueryRow(ctx, `SELECT last_checkin,checkin_streak FROM users WHERE id=$1 FOR UPDATE`, viewer.ID).Scan(&last, &streak); err != nil {
			sendErr(w, err)
			return
		}
		now := time.Now()
		today := now.Format("2006-01-02")
		if last > 0 && time.Unix(last, 0).Format("2006-01-02") == today {
			sendJSON(w, 200, map[string]any{"ok": true, "already": true,
				"points": viewer.Points, "checked_in_today": true, "streak": streak})
			return
		}
		// Consecutive days: yesterday -> streak+1, otherwise reset.
		if last > 0 && time.Unix(last, 0).Format("2006-01-02") == now.AddDate(0, 0, -1).Format("2006-01-02") {
			streak++
		} else {
			streak = 1
		}
		reward := checkinReward(cfg, streak)
		balance, err := addPointsTx(ctx, tx, viewer.ID, reward,
			fmt.Sprintf("每日签到（连续第 %d 天）", streak), 0)
		if err != nil {
			sendErr(w, err)
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET last_checkin=$2,checkin_streak=$3 WHERE id=$1`,
			viewer.ID, now.Unix(), streak); err != nil {
			sendErr(w, err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "already": false,
			"reward": reward, "points": balance, "checked_in_today": true, "streak": streak})
	case path == "/api/user/leaderboard" && r.Method == "GET":
		// 积分排行榜：贡献多（分享条数）的排前面，其次被查看次数、积分。
		rows, _ := pool.Query(context.Background(), `
SELECT u.username,u.points,u.vip_until,
 (SELECT COUNT(*) FROM user_resources r WHERE r.user_id=u.id),
 (SELECT COALESCE(SUM(r.unlocks),0) FROM user_resources r WHERE r.user_id=u.id)
FROM users u WHERE NOT u.disabled
ORDER BY 3 DESC, 4 DESC, u.points DESC, u.id LIMIT 50`)
		board := []map[string]any{}
		if rows != nil {
			defer rows.Close()
			rank := 0
			for rows.Next() {
				var name string
				var points, uploads, unlocks, vipUntil int64
				if rows.Scan(&name, &points, &vipUntil, &uploads, &unlocks) == nil {
					rank++
					board = append(board, map[string]any{"rank": rank, "username": name, "level": levelTitle(points),
						"points": points, "uploads": uploads, "unlocks": unlocks,
						"is_vip": isVIPAt(vipUntil, time.Now().Unix())})
				}
			}
		}
		sendJSON(w, 200, map[string]any{"items": board})
	case path == "/api/user/my-resources" && r.Method == "GET":
		// 我的分享：用户自己可删自己上传的资源（DELETE /api/user/resources）。
		if viewer == nil {
			sendJSON(w, 401, map[string]any{"error": "先注册/登录用户账号"})
			return
		}
		rows, _ := pool.Query(context.Background(), `
SELECT r.id,r.scene_slug,r.scene_title,r.title,r.hidden,r.unlocks,r.created,
 (SELECT COUNT(*) FROM resource_likes l WHERE l.resource_id=r.id),
 (SELECT COUNT(*) FROM resource_reports rp WHERE rp.resource_id=r.id)
FROM user_resources r WHERE r.user_id=$1 ORDER BY r.created DESC LIMIT 200`, viewer.ID)
		items := []userResource{}
		if rows != nil {
			defer rows.Close()
			for rows.Next() {
				var it userResource
				if rows.Scan(&it.ID, &it.SceneSlug, &it.SceneTitle, &it.Title,
					&it.Hidden, &it.Unlocks, &it.Created, &it.Likes, &it.Reports) == nil {
					it.Mine = true
					items = append(items, it)
				}
			}
		}
		sendJSON(w, 200, map[string]any{"items": items})
	case path == "/api/user/resources/report" && r.Method == "POST":
		if viewer == nil {
			sendJSON(w, 401, map[string]any{"error": "先注册/登录用户账号再举报"})
			return
		}
		var d struct {
			ID     int64  `json:"id"`
			Reason string `json:"reason"`
		}
		if err := bodyJSON(r, &d); err != nil || d.ID == 0 {
			sendErr(w, fmt.Errorf("资源 id 必填"))
			return
		}
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		var ownerID int64
		if err := tx.QueryRow(ctx, `SELECT user_id FROM user_resources WHERE id=$1`, d.ID).Scan(&ownerID); err != nil {
			sendErr(w, fmt.Errorf("资源不存在"))
			return
		}
		if ownerID == viewer.ID {
			sendErr(w, fmt.Errorf("不能举报自己分享的资源"))
			return
		}
		tag, err := tx.Exec(ctx,
			`INSERT INTO resource_reports(user_id,resource_id,reason,created) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
			viewer.ID, d.ID, strings.TrimSpace(d.Reason), time.Now().Unix())
		if err != nil {
			sendErr(w, err)
			return
		}
		if tag.RowsAffected() == 0 {
			sendErr(w, fmt.Errorf("你已经举报过这条资源了"))
			return
		}
		cfg := loadPointsConfig()
		balance, err := addPointsTx(ctx, tx, viewer.ID, cfg.ReportReward, "举报失效资源奖励", d.ID)
		if err != nil {
			sendErr(w, err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "reward": cfg.ReportReward, "points": balance})
	case (path == "/api/user/resources/like" || path == "/api/user/resources/favorite") && r.Method == "POST":
		if viewer == nil {
			sendJSON(w, 401, map[string]any{"error": "先注册/登录用户账号"})
			return
		}
		var d struct {
			ID int64 `json:"id"`
		}
		if err := bodyJSON(r, &d); err != nil || d.ID == 0 {
			sendErr(w, fmt.Errorf("资源 id 必填"))
			return
		}
		table := "resource_likes"
		if strings.HasSuffix(path, "/favorite") {
			table = "resource_favorites"
		}
		var exists bool
		_ = pool.QueryRow(context.Background(),
			`SELECT EXISTS(SELECT 1 FROM user_resources WHERE id=$1)`, d.ID).Scan(&exists)
		if !exists {
			sendErr(w, fmt.Errorf("资源不存在"))
			return
		}
		tag, err := pool.Exec(context.Background(),
			`DELETE FROM `+table+` WHERE user_id=$1 AND resource_id=$2`, viewer.ID, d.ID)
		if err != nil {
			sendErr(w, err)
			return
		}
		on := false
		if tag.RowsAffected() == 0 {
			if _, err := pool.Exec(context.Background(),
				`INSERT INTO `+table+`(user_id,resource_id,created) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`,
				viewer.ID, d.ID, time.Now().Unix()); err != nil {
				sendErr(w, err)
				return
			}
			on = true
		}
		var count int64
		_ = pool.QueryRow(context.Background(),
			`SELECT COUNT(*) FROM `+table+` WHERE resource_id=$1`, d.ID).Scan(&count)
		sendJSON(w, 200, map[string]any{"ok": true, "on": on, "count": count})
	case path == "/api/user/favorites" && r.Method == "GET":
		if viewer == nil {
			sendJSON(w, 401, map[string]any{"error": "先注册/登录用户账号"})
			return
		}
		rows, _ := pool.Query(context.Background(), `
SELECT r.scene_slug FROM resource_favorites f
JOIN user_resources r ON r.id=f.resource_id
WHERE f.user_id=$1 ORDER BY f.created DESC`, viewer.ID)
		slugs := []string{}
		seen := map[string]bool{}
		if rows != nil {
			defer rows.Close()
			for rows.Next() {
				var slug string
				if rows.Scan(&slug) == nil && !seen[slug] {
					seen[slug] = true
					slugs = append(slugs, slug)
				}
			}
		}
		items := []userResource{}
		for _, slug := range slugs {
			for _, r := range listUserResources(slug, viewer, admin, ownerFree) {
				if r.Favorited {
					items = append(items, r)
				}
			}
		}
		sendJSON(w, 200, map[string]any{"items": items})
	case path == "/api/user/resources" && r.Method == "GET":
		sendJSON(w, 200, map[string]any{
			"items": listUserResources(r.URL.Query().Get("scene"), viewer, admin, ownerFree)})
	case path == "/api/user/resources" && r.Method == "POST":
		if viewer == nil {
			sendJSON(w, 401, map[string]any{"error": "先注册/登录用户账号再分享资源"})
			return
		}
		var d struct {
			Scene      Scene  `json:"scene"`
			Title      string `json:"title"`
			Link       string `json:"link"`
			SizeText   string `json:"size_text"`
			Resolution string `json:"resolution"`
			Source     string `json:"source"`
			SubLang    string `json:"sub_lang"`
			SubType    string `json:"sub_type"`
			Note       string `json:"note"`
			Hidden     bool   `json:"hidden"`
			Price      *int64 `json:"price"`
		}
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		slug := strings.TrimSpace(firstNonEmpty(d.Scene.Slug, d.Scene.ID))
		if slug == "" {
			sendErr(w, fmt.Errorf("场景信息缺失，请在影片详情页分享"))
			return
		}
		cfg := loadPointsConfig()
		res := userResource{Title: d.Title, Link: d.Link, SizeText: d.SizeText,
			Resolution: d.Resolution, Source: d.Source, SubLang: d.SubLang,
			SubType: d.SubType, Note: d.Note, Hidden: d.Hidden}
		if err := normalizeUserResource(&res, cfg); err != nil {
			sendErr(w, err)
			return
		}
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		// Same user + same scene + same link: no duplicate, no
		// second upload reward (anti-farming).
		var dup int64
		_ = tx.QueryRow(ctx,
			`SELECT id FROM user_resources WHERE user_id=$1 AND scene_slug=$2 AND link=$3`,
			viewer.ID, slug, res.Link).Scan(&dup)
		if dup != 0 {
			sendErr(w, fmt.Errorf("你已经分享过这个链接了"))
			return
		}
		var id int64
		now := time.Now().Unix()
		err = tx.QueryRow(ctx, `
INSERT INTO user_resources(user_id,scene_slug,scene_id,scene_title,scene_site,
 scene_date,scene_code,title,link,link_type,size_text,size_bytes,resolution,
 source,sub_lang,sub_type,note,hidden,price,created)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
RETURNING id`, viewer.ID, slug, d.Scene.ID, d.Scene.Title, d.Scene.Site,
			d.Scene.Date, firstNonEmpty(d.Scene.Code, d.Scene.ExternalID),
			res.Title, res.Link, res.LinkType, res.SizeText, res.SizeBytes,
			res.Resolution, res.Source, res.SubLang, res.SubType, res.Note,
			res.Hidden, res.Price, now).Scan(&id)
		if err != nil {
			sendErr(w, err)
			return
		}
		balance, err := addPointsTx(ctx, tx, viewer.ID, cfg.UploadReward, "分享资源奖励", id)
		if err != nil {
			sendErr(w, err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		logInfo("用户 %s 分享资源 #%d《%s》", viewer.Username, id, res.Title)
		sendJSON(w, 200, map[string]any{"ok": true, "id": id,
			"reward": cfg.UploadReward, "points": balance})
	case path == "/api/user/resources/unlock" && r.Method == "POST":
		if viewer == nil && !admin {
			sendJSON(w, 401, map[string]any{"error": "先注册/登录用户账号再查看链接"})
			return
		}
		var d struct {
			ID int64 `json:"id"`
		}
		if err := bodyJSON(r, &d); err != nil || d.ID == 0 {
			sendErr(w, fmt.Errorf("资源 id 必填"))
			return
		}
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		var ownerID int64
		var link string
		var hidden bool
		err = tx.QueryRow(ctx,
			`SELECT user_id,link,hidden FROM user_resources WHERE id=$1 FOR UPDATE`, d.ID).
			Scan(&ownerID, &link, &hidden)
		if err != nil {
			sendErr(w, fmt.Errorf("资源不存在"))
			return
		}
		cfg := loadPointsConfig()
		price := cfg.ViewCost // fixed 10
		balance := int64(0)
		if viewer != nil {
			balance = viewer.Points
		}
		already := false
		if viewer != nil {
			var n int
			_ = tx.QueryRow(ctx,
				`SELECT COUNT(*) FROM resource_unlocks WHERE user_id=$1 AND resource_id=$2`,
				viewer.ID, d.ID).Scan(&n)
			already = n > 0
		}
		free := !hidden || ownerFree || already ||
			(viewer != nil && viewer.ID == ownerID)
		ownerShare, fee := int64(0), int64(0)
		if !free {
			// Viewer pays 10: uploader 90% (9), site fee 10% (1).
			ownerShare, fee = splitPoints(price, cfg.FeePercent)
			bal, err := addPointsTx(ctx, tx, viewer.ID, -price, "查看资源", d.ID)
			if err != nil {
				sendErr(w, fmt.Errorf("积分不足：查看需要 %d 积分，你有 %d 积分（签到/分享资源可赚积分）", price, viewer.Points))
				return
			}
			balance = bal
			if _, err := addPointsTx(ctx, tx, ownerID, ownerShare, "资源被查看收入", d.ID); err != nil {
				sendErr(w, err)
				return
			}
			if err := addSiteFeeTx(ctx, tx, fee); err != nil {
				sendErr(w, err)
				return
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO resource_unlocks(user_id,resource_id,created) VALUES($1,$2,$3)
				 ON CONFLICT DO NOTHING`, viewer.ID, d.ID, time.Now().Unix()); err != nil {
				sendErr(w, err)
				return
			}
			if _, err := tx.Exec(ctx,
				`UPDATE user_resources SET unlocks=unlocks+1 WHERE id=$1`, d.ID); err != nil {
				sendErr(w, err)
				return
			}
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		paid := price
		if free {
			paid = 0
		}
		sendJSON(w, 200, map[string]any{"ok": true, "link": link,
			"paid": paid, "owner_share": ownerShare, "fee": fee, "points": balance})
	case path == "/api/user/resources" && r.Method == "DELETE":
		id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if id == 0 || (viewer == nil && !admin) {
			sendJSON(w, 401, map[string]any{"error": "先登录"})
			return
		}
		var ownerID int64
		if err := pool.QueryRow(context.Background(),
			`SELECT user_id FROM user_resources WHERE id=$1`, id).Scan(&ownerID); err != nil {
			sendErr(w, fmt.Errorf("资源不存在"))
			return
		}
		if !admin && viewer.ID != ownerID {
			sendJSON(w, 403, map[string]any{"error": "只能删自己分享的资源"})
			return
		}
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		if err := deleteUserResourceTx(ctx, tx, id); err != nil {
			sendErr(w, err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/user/points" && r.Method == "GET":
		if viewer == nil {
			sendJSON(w, 401, map[string]any{"error": "先登录"})
			return
		}
		rows, _ := pool.Query(context.Background(),
			`SELECT delta,balance,reason,ref_id,created FROM points_ledger WHERE user_id=$1 ORDER BY id DESC LIMIT 50`, viewer.ID)
		ledger := []map[string]any{}
		if rows != nil {
			defer rows.Close()
			for rows.Next() {
				var delta, balance, ref, created int64
				var reason string
				if rows.Scan(&delta, &balance, &reason, &ref, &created) == nil {
					ledger = append(ledger, map[string]any{"delta": delta, "balance": balance,
						"reason": reason, "ref_id": ref, "created": created})
				}
			}
		}
		var uploads int64
		_ = pool.QueryRow(context.Background(),
			`SELECT COUNT(*) FROM user_resources WHERE user_id=$1`, viewer.ID).Scan(&uploads)
		viewer.InviteCode = ensureInviteCode(viewer)
		_ = pool.QueryRow(context.Background(),
			`SELECT COUNT(*) FROM users WHERE invited_by=$1`, viewer.ID).Scan(&viewer.Invites)
		sendJSON(w, 200, map[string]any{"user": viewer, "uploads": uploads,
			"ledger": ledger, "points_config": loadPointsConfig(),
			"checked_in_today": checkedInToday(viewer)})
	case path == "/api/admin/users" && r.Method == "GET":
		if !admin {
			sendJSON(w, 403, map[string]any{"error": "只有站长（访问密码登录）能管理用户"})
			return
		}
		rows, _ := pool.Query(context.Background(), `
SELECT u.id,u.username,u.points,u.disabled,u.created,u.vip_until,
 (SELECT COUNT(*) FROM user_resources r WHERE r.user_id=u.id)
FROM users u ORDER BY u.id`)
		users := []userAccount{}
		if rows != nil {
			defer rows.Close()
			for rows.Next() {
				var u userAccount
				if rows.Scan(&u.ID, &u.Username, &u.Points, &u.Disabled, &u.Created, &u.VipUntil, &u.Uploads) == nil {
					u.Level = levelTitle(u.Points)
					u.IsVip = isVIPAt(u.VipUntil, time.Now().Unix())
					users = append(users, u)
				}
			}
		}
		sendJSON(w, 200, map[string]any{"users": users, "points_config": loadPointsConfig(), "site_fees": siteFeesTotal()})
	case path == "/api/admin/users/adjust" && r.Method == "POST":
		if !admin {
			sendJSON(w, 403, map[string]any{"error": "只有站长能调整积分"})
			return
		}
		var d struct {
			ID       int64  `json:"id"`
			Delta    int64  `json:"delta"`    // 送/扣积分（正=送）
			Disabled *bool  `json:"disabled"` // 停用/启用
			VipDays  *int64 `json:"vip_days"` // 送 VIP：正=天数，-1=永久，0=取消
			Reason   string `json:"reason"`
		}
		if err := bodyJSON(r, &d); err != nil || d.ID == 0 {
			sendErr(w, fmt.Errorf("用户 id 必填"))
			return
		}
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		balance := int64(0)
		vipUntil := int64(0)
		if d.Delta != 0 {
			reason := strings.TrimSpace(d.Reason)
			if reason == "" {
				if d.Delta > 0 {
					reason = "站长赠送积分"
				} else {
					reason = "站长调整"
				}
			}
			bal, err := addPointsTx(ctx, tx, d.ID, d.Delta, reason, 0)
			if err != nil {
				sendErr(w, err)
				return
			}
			balance = bal
		}
		if d.VipDays != nil {
			var cur int64
			if err := tx.QueryRow(ctx, `SELECT vip_until FROM users WHERE id=$1 FOR UPDATE`, d.ID).Scan(&cur); err != nil {
				sendErr(w, fmt.Errorf("用户不存在"))
				return
			}
			until, err := grantVIPUntil(time.Now().Unix(), cur, *d.VipDays)
			if err != nil {
				sendErr(w, err)
				return
			}
			vipUntil = until
			if _, err := tx.Exec(ctx, `UPDATE users SET vip_until=$2 WHERE id=$1`, d.ID, until); err != nil {
				sendErr(w, err)
				return
			}
		}
		if d.Disabled != nil {
			if _, err := tx.Exec(ctx, `UPDATE users SET disabled=$2 WHERE id=$1`, d.ID, *d.Disabled); err != nil {
				sendErr(w, err)
				return
			}
			if *d.Disabled {
				_, _ = tx.Exec(ctx, `DELETE FROM user_sessions WHERE user_id=$1`, d.ID)
			}
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "points": balance,
			"vip_until": vipUntil, "is_vip": isVIPAt(vipUntil, time.Now().Unix())})
	case path == "/api/admin/users/resources" && r.Method == "GET":
		// 站长查看某用户上传的资源（可逐条删除）。
		if !admin {
			sendJSON(w, 403, map[string]any{"error": "只有站长能管理用户资源"})
			return
		}
		uid, _ := strconv.ParseInt(r.URL.Query().Get("user_id"), 10, 64)
		if uid == 0 {
			sendErr(w, fmt.Errorf("user_id 必填"))
			return
		}
		rows, _ := pool.Query(context.Background(), `
SELECT r.id,r.scene_slug,r.scene_title,r.title,r.hidden,r.unlocks,r.created,
 (SELECT COUNT(*) FROM resource_likes l WHERE l.resource_id=r.id),
 (SELECT COUNT(*) FROM resource_reports rp WHERE rp.resource_id=r.id)
FROM user_resources r WHERE r.user_id=$1 ORDER BY r.created DESC LIMIT 200`, uid)
		items := []userResource{}
		if rows != nil {
			defer rows.Close()
			for rows.Next() {
				var it userResource
				if rows.Scan(&it.ID, &it.SceneSlug, &it.SceneTitle, &it.Title,
					&it.Hidden, &it.Unlocks, &it.Created, &it.Likes, &it.Reports) == nil {
					it.UserID = uid
					items = append(items, it)
				}
			}
		}
		sendJSON(w, 200, map[string]any{"items": items})
	case path == "/api/admin/users/resources" && r.Method == "DELETE":
		// 站长删除用户上传的资源。
		if !admin {
			sendJSON(w, 403, map[string]any{"error": "只有站长能删除用户资源"})
			return
		}
		id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if id == 0 {
			sendErr(w, fmt.Errorf("资源 id 必填"))
			return
		}
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		if err := deleteUserResourceTx(ctx, tx, id); err != nil {
			sendErr(w, err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/admin/users" && r.Method == "DELETE":
		// 站长删除用户账号（连同其上传资源、会话、流水一并删除）。
		if !admin {
			sendJSON(w, 403, map[string]any{"error": "只有站长能删除用户"})
			return
		}
		uid, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		if uid == 0 {
			sendErr(w, fmt.Errorf("用户 id 必填"))
			return
		}
		ctx := context.Background()
		tx, err := pool.Begin(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(ctx)
		rows, err := tx.Query(ctx, `SELECT id FROM user_resources WHERE user_id=$1`, uid)
		if err != nil {
			sendErr(w, err)
			return
		}
		var resIDs []int64
		for rows.Next() {
			var rid int64
			if rows.Scan(&rid) == nil {
				resIDs = append(resIDs, rid)
			}
		}
		rows.Close()
		for _, rid := range resIDs {
			if err := deleteUserResourceTx(ctx, tx, rid); err != nil {
				sendErr(w, err)
				return
			}
		}
		for _, q := range []string{
			`DELETE FROM resource_unlocks WHERE user_id=$1`,
			`DELETE FROM resource_reports WHERE user_id=$1`,
			`DELETE FROM resource_likes WHERE user_id=$1`,
			`DELETE FROM resource_favorites WHERE user_id=$1`,
			`DELETE FROM points_ledger WHERE user_id=$1`,
			`DELETE FROM user_sessions WHERE user_id=$1`,
			`UPDATE users SET invited_by=0 WHERE invited_by=$1`,
			`DELETE FROM users WHERE id=$1`,
		} {
			if _, err := tx.Exec(ctx, q, uid); err != nil {
				sendErr(w, err)
				return
			}
		}
		if err := tx.Commit(ctx); err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "deleted_resources": len(resIDs)})
	default:
		sendJSON(w, 404, map[string]any{"error": "not found"})
	}
}

// downloadCharge is one paid 115 download, kept so a failed
// download can be refunded in full (viewer, uploader share, fee).
type downloadCharge struct {
	Viewer     *userAccount
	Cost       int64
	OwnerID    int64
	OwnerShare int64
	Fee        int64
	ResourceID int64 // user resource paid via this download (0 = searched resource)
}

// chargeDownloadPoints applies the fixed download cost (10) for
// registered users. The owner (app-password session, highest
// level) downloads any resource for free, even when also logged
// in to a registered user account.
// A user resource already paid for (viewed) or own uploads are not
// charged twice; a public user resource charges 10 split 90/10 to
// the uploader/site; a searched resource charges 10 to the site.
// The charge happens before the download and is refunded on
// failure by refundDownloadPoints.
func chargeDownloadPoints(r *http.Request, userResourceID int64, magnet string) (*downloadCharge, string) {
	if isAdmin(r) {
		return nil, "" // 站长最高等级，下载任何资源不需要积分
	}
	cfg := loadPointsConfig()
	viewer := currentUser(r)
	if viewer == nil {
		return nil, fmt.Sprintf("下载到 115 需要 %d 积分，请先注册/登录用户账号", cfg.DownloadCost)
	}
	if viewer.IsVip {
		return nil, "" // VIP 有效期内下载免积分
	}
	if cfg.DownloadCost <= 0 {
		return nil, ""
	}
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, err.Error()
	}
	defer tx.Rollback(ctx)
	ch := &downloadCharge{Viewer: viewer, Cost: cfg.DownloadCost, Fee: cfg.DownloadCost}
	if userResourceID > 0 {
		var ownerID int64
		var link string
		var hidden bool
		err := tx.QueryRow(ctx,
			`SELECT user_id,link,hidden FROM user_resources WHERE id=$1 FOR UPDATE`, userResourceID).
			Scan(&ownerID, &link, &hidden)
		if err != nil || link != strings.TrimSpace(magnet) {
			return nil, "用户分享资源不存在或链接对不上"
		}
		var n int
		_ = tx.QueryRow(ctx,
			`SELECT COUNT(*) FROM resource_unlocks WHERE user_id=$1 AND resource_id=$2`,
			viewer.ID, userResourceID).Scan(&n)
		if ownerID == viewer.ID || n > 0 {
			return nil, "" // own or already paid to view: no second charge
		}
		if hidden {
			return nil, fmt.Sprintf("先花 %d 积分查看链接，再下载（下载不再重复扣分）", cfg.ViewCost)
		}
		ch.OwnerID = ownerID
		ch.ResourceID = userResourceID
		ch.OwnerShare, ch.Fee = splitPoints(cfg.DownloadCost, cfg.FeePercent)
	}
	if _, err := addPointsTx(ctx, tx, viewer.ID, -ch.Cost, "下载到 115", ch.ResourceID); err != nil {
		return nil, fmt.Sprintf("积分不足：下载需要 %d 积分，你有 %d 积分（签到/分享资源可赚积分）", ch.Cost, viewer.Points)
	}
	if ch.OwnerID > 0 && ch.OwnerShare > 0 {
		if _, err := addPointsTx(ctx, tx, ch.OwnerID, ch.OwnerShare, "资源被下载收入", ch.ResourceID); err != nil {
			return nil, err.Error()
		}
	}
	if err := addSiteFeeTx(ctx, tx, ch.Fee); err != nil {
		return nil, err.Error()
	}
	if ch.ResourceID > 0 {
		if _, err := tx.Exec(ctx,
			`INSERT INTO resource_unlocks(user_id,resource_id,created) VALUES($1,$2,$3)
			 ON CONFLICT DO NOTHING`, viewer.ID, ch.ResourceID, time.Now().Unix()); err != nil {
			return nil, err.Error()
		}
		if _, err := tx.Exec(ctx,
			`UPDATE user_resources SET unlocks=unlocks+1 WHERE id=$1`, ch.ResourceID); err != nil {
			return nil, err.Error()
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err.Error()
	}
	return ch, ""
}

func refundDownloadPoints(ch *downloadCharge) {
	if ch == nil || ch.Viewer == nil || ch.Cost <= 0 {
		return
	}
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if err := forceAddPointsTx(ctx, tx, ch.Viewer.ID, ch.Cost, "下载失败退回", ch.ResourceID); err != nil {
		return
	}
	if ch.OwnerID > 0 && ch.OwnerShare > 0 {
		if err := forceAddPointsTx(ctx, tx, ch.OwnerID, -ch.OwnerShare, "下载失败退回分成", ch.ResourceID); err != nil {
			return
		}
	}
	if err := addSiteFeeTx(ctx, tx, -ch.Fee); err != nil {
		return
	}
	if ch.ResourceID > 0 {
		_, _ = tx.Exec(ctx, `DELETE FROM resource_unlocks WHERE user_id=$1 AND resource_id=$2`,
			ch.Viewer.ID, ch.ResourceID)
		_, _ = tx.Exec(ctx, `UPDATE user_resources SET unlocks=GREATEST(unlocks-1,0) WHERE id=$1`, ch.ResourceID)
	}
	_ = tx.Commit(ctx)
}
