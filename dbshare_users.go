package main

// User/points data in the database export (migration must not lose
// accounts): users (incl. password hash, points, VIP), uploaded
// resources, unlocks/likes/favorites/reports, points ledger and
// points-rule settings ride along in the same export file.
//
// Import merges by username (ids are remapped): a fresh site gets
// the accounts back exactly (same password, points, VIP, uploads);
// an existing username keeps its local password and takes the
// higher points/VIP, so importing someone else's file cannot
// hijack an existing account. Sessions are not exported (users
// log in again after migration). Settings secrets (keys/cookies)
// are still never exported.
//
// WARNING: the export file now contains password hashes and hidden
// user-resource links. Treat it as a private backup: GitHub
// auto-export refuses to write it to a public repo (see dbshare.go).

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

type exportUser struct {
	ID            int64  `json:"id"`
	Username      string `json:"username"`
	PassHash      string `json:"pass_hash"`
	Points        int64  `json:"points"`
	Disabled      bool   `json:"disabled,omitempty"`
	Created       int64  `json:"created,omitempty"`
	LastLogin     int64  `json:"last_login,omitempty"`
	LastCheckin   int64  `json:"last_checkin,omitempty"`
	CheckinStreak int64  `json:"checkin_streak,omitempty"`
	InviteCode    string `json:"invite_code,omitempty"`
	InvitedBy     int64  `json:"invited_by,omitempty"`
	VipUntil      int64  `json:"vip_until,omitempty"`
}

type exportUserResource struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	SceneSlug  string `json:"scene_slug"`
	SceneID    string `json:"scene_id,omitempty"`
	SceneTitle string `json:"scene_title,omitempty"`
	SceneSite  string `json:"scene_site,omitempty"`
	SceneDate  string `json:"scene_date,omitempty"`
	SceneCode  string `json:"scene_code,omitempty"`
	Title      string `json:"title"`
	Link       string `json:"link"`
	LinkType   string `json:"link_type,omitempty"`
	SizeText   string `json:"size_text,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	Source     string `json:"source,omitempty"`
	SubLang    string `json:"sub_lang,omitempty"`
	SubType    string `json:"sub_type,omitempty"`
	Note       string `json:"note,omitempty"`
	Hidden     bool   `json:"hidden"`
	Price      int64  `json:"price,omitempty"`
	Unlocks    int64  `json:"unlocks,omitempty"`
	Created    int64  `json:"created,omitempty"`
}

type exportRelation struct {
	UserID     int64  `json:"user_id"`
	ResourceID int64  `json:"resource_id"`
	Reason     string `json:"reason,omitempty"` // reports only
	Created    int64  `json:"created,omitempty"`
}

type exportLedgerRow struct {
	ID      int64  `json:"id"`
	UserID  int64  `json:"user_id"`
	Delta   int64  `json:"delta"`
	Balance int64  `json:"balance"`
	Reason  string `json:"reason,omitempty"`
	RefID   int64  `json:"ref_id,omitempty"`
	Created int64  `json:"created,omitempty"`
}

// pointsSettingKeys are the only settings exported (points rules +
// site-fee pool). No secrets, no dirs/rules/tasks.
var pointsSettingKeys = []string{
	"points_register", "points_daily", "points_checkin_step",
	"points_checkin_cap", "points_report", "points_invite",
	"points_upload", "points_view", "points_download",
	"points_fee_percent", "points_site_fees",
}

// buildUserExport fills the user/points sections of an export.
func buildUserExport(ctx context.Context, exp *cacheExport) error {
	exp.Users = []exportUser{}
	rows, err := pool.Query(ctx, `
SELECT id,username,pass_hash,points,disabled,created,last_login,
 last_checkin,checkin_streak,invite_code,invited_by,vip_until
FROM users ORDER BY id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var u exportUser
		if err := rows.Scan(&u.ID, &u.Username, &u.PassHash, &u.Points,
			&u.Disabled, &u.Created, &u.LastLogin, &u.LastCheckin,
			&u.CheckinStreak, &u.InviteCode, &u.InvitedBy, &u.VipUntil); err != nil {
			rows.Close()
			return err
		}
		exp.Users = append(exp.Users, u)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	exp.UserResources = []exportUserResource{}
	rows, err = pool.Query(ctx, `
SELECT id,user_id,scene_slug,scene_id,scene_title,scene_site,scene_date,
 scene_code,title,link,link_type,size_text,size_bytes,resolution,source,
 sub_lang,sub_type,note,hidden,price,unlocks,created
FROM user_resources ORDER BY id`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var r exportUserResource
		if err := rows.Scan(&r.ID, &r.UserID, &r.SceneSlug, &r.SceneID,
			&r.SceneTitle, &r.SceneSite, &r.SceneDate, &r.SceneCode,
			&r.Title, &r.Link, &r.LinkType, &r.SizeText, &r.SizeBytes,
			&r.Resolution, &r.Source, &r.SubLang, &r.SubType, &r.Note,
			&r.Hidden, &r.Price, &r.Unlocks, &r.Created); err != nil {
			rows.Close()
			return err
		}
		exp.UserResources = append(exp.UserResources, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	rel := func(table string, withReason bool) ([]exportRelation, error) {
		out := []exportRelation{}
		q := `SELECT user_id,resource_id,created FROM ` + table + ` ORDER BY user_id,resource_id`
		if withReason {
			q = `SELECT user_id,resource_id,reason,created FROM ` + table + ` ORDER BY user_id,resource_id`
		}
		rows, err := pool.Query(ctx, q)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var r exportRelation
			var err error
			if withReason {
				err = rows.Scan(&r.UserID, &r.ResourceID, &r.Reason, &r.Created)
			} else {
				err = rows.Scan(&r.UserID, &r.ResourceID, &r.Created)
			}
			if err != nil {
				return nil, err
			}
			out = append(out, r)
		}
		return out, rows.Err()
	}
	if exp.ResourceUnlocks, err = rel("resource_unlocks", false); err != nil {
		return err
	}
	if exp.ResourceLikes, err = rel("resource_likes", false); err != nil {
		return err
	}
	if exp.ResourceFavorites, err = rel("resource_favorites", false); err != nil {
		return err
	}
	if exp.ResourceReports, err = rel("resource_reports", true); err != nil {
		return err
	}

	exp.PointsLedger = []exportLedgerRow{}
	rows, err = pool.Query(ctx, `
SELECT id,user_id,delta,balance,reason,ref_id,created
FROM points_ledger ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r exportLedgerRow
		if err := rows.Scan(&r.ID, &r.UserID, &r.Delta, &r.Balance,
			&r.Reason, &r.RefID, &r.Created); err != nil {
			return err
		}
		exp.PointsLedger = append(exp.PointsLedger, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}

	exp.PointsSettings = map[string]string{}
	for _, k := range pointsSettingKeys {
		if v := strings.TrimSpace(getSetting(k, "")); v != "" {
			exp.PointsSettings[k] = v
		}
	}
	return nil
}

// importUserExport merges the user/points sections inside the
// import transaction. See file header for merge rules.
func importUserExport(ctx context.Context, tx pgx.Tx, exp *cacheExport, res *importResult) error {
	userMap := map[int64]int64{} // exported id -> local id
	for _, u := range exp.Users {
		u.Username = strings.TrimSpace(u.Username)
		if u.ID == 0 || u.Username == "" || u.PassHash == "" {
			res.UsersSkipped++
			continue
		}
		var localID int64
		err := tx.QueryRow(ctx, `SELECT id FROM users WHERE username=$1`, u.Username).Scan(&localID)
		if err == pgx.ErrNoRows {
			// Fresh account: restore exactly (password hash too, so
			// the user logs in with the same password). Invite code
			// is dropped if another local user already holds it.
			code := u.InviteCode
			if code != "" {
				var n int
				_ = tx.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE invite_code=$1`, code).Scan(&n)
				if n > 0 {
					code = ""
				}
			}
			err = tx.QueryRow(ctx, `
INSERT INTO users(username,pass_hash,points,disabled,created,last_login,
 last_checkin,checkin_streak,invite_code,invited_by,vip_until)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,0,$10) RETURNING id`,
				u.Username, u.PassHash, u.Points, u.Disabled, u.Created,
				u.LastLogin, u.LastCheckin, u.CheckinStreak, code, u.VipUntil).Scan(&localID)
			if err != nil {
				return err
			}
			res.UsersInserted++
		} else if err != nil {
			return err
		} else {
			// Existing username: keep local password, take the
			// higher points/VIP/check-in, fill empty invite code.
			if _, err := tx.Exec(ctx, `
UPDATE users SET points=GREATEST(points,$2), vip_until=GREATEST(vip_until,$3),
 disabled=disabled OR $4, last_checkin=GREATEST(last_checkin,$5),
 checkin_streak=GREATEST(checkin_streak,$6),
 invite_code=CASE WHEN invite_code='' AND $7<>''
   AND NOT EXISTS(SELECT 1 FROM users o WHERE o.invite_code=$7 AND o.id<>$1)
   THEN $7 ELSE invite_code END
WHERE id=$1`, localID, u.Points, u.VipUntil, u.Disabled,
				u.LastCheckin, u.CheckinStreak, u.InviteCode); err != nil {
				return err
			}
			res.UsersUpdated++
		}
		userMap[u.ID] = localID
	}
	// Invited-by links, remapped, only where locally unset.
	for _, u := range exp.Users {
		localID, ok := userMap[u.ID]
		inviterID, ok2 := userMap[u.InvitedBy]
		if !ok || !ok2 || u.InvitedBy == 0 || localID == inviterID {
			continue
		}
		if _, err := tx.Exec(ctx,
			`UPDATE users SET invited_by=$2 WHERE id=$1 AND invited_by=0`,
			localID, inviterID); err != nil {
			return err
		}
	}

	resMap := map[int64]int64{}
	for _, r := range exp.UserResources {
		ownerID, ok := userMap[r.UserID]
		if !ok || r.ID == 0 || r.SceneSlug == "" || r.Link == "" || r.Title == "" {
			res.UserResourcesSkipped++
			continue
		}
		var localID int64
		err := tx.QueryRow(ctx, `
SELECT id FROM user_resources WHERE user_id=$1 AND scene_slug=$2 AND link=$3
ORDER BY id LIMIT 1`, ownerID, r.SceneSlug, r.Link).Scan(&localID)
		if err == pgx.ErrNoRows {
			err = tx.QueryRow(ctx, `
INSERT INTO user_resources(user_id,scene_slug,scene_id,scene_title,scene_site,
 scene_date,scene_code,title,link,link_type,size_text,size_bytes,resolution,
 source,sub_lang,sub_type,note,hidden,price,unlocks,created)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)
RETURNING id`, ownerID, r.SceneSlug, r.SceneID, r.SceneTitle, r.SceneSite,
				r.SceneDate, r.SceneCode, r.Title, r.Link, r.LinkType, r.SizeText,
				r.SizeBytes, r.Resolution, r.Source, r.SubLang, r.SubType, r.Note,
				r.Hidden, r.Price, r.Unlocks, r.Created).Scan(&localID)
			if err != nil {
				return err
			}
			res.UserResourcesInserted++
		} else if err != nil {
			return err
		} else {
			if _, err := tx.Exec(ctx,
				`UPDATE user_resources SET unlocks=GREATEST(unlocks,$2) WHERE id=$1`,
				localID, r.Unlocks); err != nil {
				return err
			}
			res.UserResourcesSkipped++
		}
		resMap[r.ID] = localID
	}

	rel := func(table string, rows []exportRelation, withReason bool) error {
		for _, r := range rows {
			uid, ok1 := userMap[r.UserID]
			rid, ok2 := resMap[r.ResourceID]
			if !ok1 || !ok2 {
				continue
			}
			var tag pgconnTag
			var err error
			if withReason {
				tag, err = tx.Exec(ctx, `INSERT INTO `+table+
					`(user_id,resource_id,reason,created) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
					uid, rid, r.Reason, r.Created)
			} else {
				tag, err = tx.Exec(ctx, `INSERT INTO `+table+
					`(user_id,resource_id,created) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`,
					uid, rid, r.Created)
			}
			if err != nil {
				return err
			}
			if tag.RowsAffected() > 0 {
				res.RelationsInserted++
			}
		}
		return nil
	}
	if err := rel("resource_unlocks", exp.ResourceUnlocks, false); err != nil {
		return err
	}
	if err := rel("resource_likes", exp.ResourceLikes, false); err != nil {
		return err
	}
	if err := rel("resource_favorites", exp.ResourceFavorites, false); err != nil {
		return err
	}
	if err := rel("resource_reports", exp.ResourceReports, true); err != nil {
		return err
	}

	for _, r := range exp.PointsLedger {
		uid, ok := userMap[r.UserID]
		if !ok {
			continue
		}
		ref := int64(0)
		if mapped, ok := resMap[r.RefID]; ok {
			ref = mapped
		}
		tag, err := tx.Exec(ctx, `
INSERT INTO points_ledger(user_id,delta,balance,reason,ref_id,created)
SELECT $1,$2,$3,$4,$5,$6 WHERE NOT EXISTS(
 SELECT 1 FROM points_ledger WHERE user_id=$1 AND delta=$2 AND balance=$3
  AND reason=$4 AND ref_id=$5 AND created=$6)`,
			uid, r.Delta, r.Balance, r.Reason, ref, r.Created)
		if err != nil {
			return err
		}
		if tag.RowsAffected() > 0 {
			res.PointsLedgerInserted++
		}
	}

	// Points-rule settings: fill only where locally unset (fresh
	// migration restores the rules, existing site keeps its own);
	// the site-fee pool takes the higher total.
	allowed := map[string]bool{}
	for _, k := range pointsSettingKeys {
		allowed[k] = true
	}
	for k, v := range exp.PointsSettings {
		if !allowed[k] {
			continue
		}
		if k == "points_site_fees" {
			n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if err != nil || n < 0 {
				continue
			}
			if _, err := tx.Exec(ctx, `
INSERT INTO settings(k,v) VALUES('points_site_fees',$1)
ON CONFLICT(k) DO UPDATE SET
 v=GREATEST(settings.v::bigint, EXCLUDED.v::bigint)::text`,
				strconv.FormatInt(n, 10)); err != nil {
				return fmt.Errorf("导入手续费累计失败: %w", err)
			}
			continue
		}
		if _, err := parsePointsSetting(v); err != nil {
			continue
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO settings(k,v) VALUES($1,$2) ON CONFLICT(k) DO NOTHING`,
			k, strings.TrimSpace(v)); err != nil {
			return err
		}
	}
	return nil
}

// pgconnTag is the RowsAffected surface of pgx command tags.
type pgconnTag interface{ RowsAffected() int64 }
