package main

import (
	"regexp"
	"strings"
	"time"
)

// ---------- naming normalization ----------
// Resource sites name the same scene differently: dots vs spaces vs
// dashes vs underscores, YY.MM.DD vs YYYY-MM-DD vs MM.DD.YY, site
// names with/without spaces, performer name order / middle names.
// Matching therefore compares compact (separator-free) forms plus
// token sets, never the raw string.

var normSplitRe = regexp.MustCompile(`[^a-z0-9]+`)

// normTokens splits into lowercase alphanumeric tokens.
func normTokens(s string) []string {
	out := []string{}
	for _, w := range normSplitRe.Split(strings.ToLower(s), -1) {
		if w != "" {
			out = append(out, w)
		}
	}
	return out
}

var stopTokens = map[string]bool{
	"the": true, "and": true, "with": true, "for": true, "her": true,
	"his": true, "she": true, "him": true, "you": true, "your": true,
	"this": true, "that": true, "from": true, "into": true, "out": true,
	"xxx": true, "mp4": true, "mkv": true, "avi": true, "wmv": true,
	"1080p": true, "720p": true, "2160p": true, "480p": true, "4k": true,
	"uhd": true, "fhd": true, "hd": true, "sd": true, "web": true,
	"webdl": true, "webrip": true, "bluray": true, "x264": true,
	"x265": true, "hevc": true, "aac": true, "dts": true, "remux": true,
	"full": true, "video": true, "scene": true, "part": true,
}

// titleTokens: deduped meaningful title words (stopwords, quality and
// container tags removed, punctuation cleaned by tokenization).
func titleTokens(title string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, w := range normTokens(title) {
		if len(w) >= 3 && !stopTokens[w] && !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return out
}

func titleKeywords(title string, n int) string {
	toks := titleTokens(title)
	if len(toks) > n {
		toks = toks[:n]
	}
	return strings.Join(toks, " ")
}

// dateVariants returns compact digit forms of the scene date in the
// orders resource sites actually use for scene codes: YYMMDD,
// YYYYMMDD, MMDDYY and MMDDYYYY. Other permutations of the same
// three numbers are NOT equivalent: e.g. for 2020-05-16 the code is
// 20.05.16, while 16.05.20 is the YY.MM.DD code of 2016-05-20.
func dateVariants(date string) []string {
	m := isoDateRe.FindStringSubmatch(date)
	if m == nil {
		return nil
	}
	y, yy, mo, d := m[1], m[1][2:], m[2], m[3]
	seen := map[string]bool{}
	out := []string{}
	for _, v := range []string{yy + mo + d, y + mo + d, mo + d + yy, mo + d + y} {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

var separatedDateRe = regexp.MustCompile(`(\d{2,4})[.\-_ /](\d{2})[.\-_ /](\d{2,4})`)

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// dateOrderConflict reports whether name contains an explicit date
// made from the scene date's year/month/day numbers in an order that
// is not one of the accepted code orders. Such a string is a
// different scene's date code (20.05.16 vs 16.05.20), so it must not
// earn code/date points merely because the same three numbers occur.
func dateOrderConflict(sc Scene, name string) bool {
	// Bracketed trailing dates are European DD.MM.YY(YY)
	// ("Vixen - Ava Amira - Title (16.06.26)"), not a permuted
	// western code; explicitNameDates reads them that way.
	name = bracketEuroDateRe.ReplaceAllString(name, " ")
	m := isoDateRe.FindStringSubmatch(sc.Date)
	if m == nil || name == "" {
		return false
	}
	y, yy, mo, d := m[1], m[1][2:], m[2], m[3]
	accepted := map[[3]string]bool{
		{yy, mo, d}: true, // YY.MM.DD, the western scene-code order
		{y, mo, d}:  true, // YYYY.MM.DD
		{mo, d, yy}: true, // MM.DD.YY
		{mo, d, y}:  true, // MM.DD.YYYY
	}
	conflict := func(parts [3]string) bool {
		if accepted[parts] {
			return false
		}
		counts := map[string]int{yy: 0, mo: 0, d: 0}
		for _, want := range []string{yy, mo, d} {
			counts[want]++
		}
		for _, part := range parts {
			if part == y {
				part = yy
			}
			if counts[part] == 0 {
				return false
			}
			counts[part]--
		}
		return true
	}

	// Separated dates anywhere in the name, e.g. Site.16.05.20 or
	// "Storm of Kings 16.05.20". Neighbouring digits mean the match
	// is only part of a longer number, not a three-part date.
	for _, loc := range separatedDateRe.FindAllStringSubmatchIndex(name, -1) {
		if loc[0] > 0 && name[loc[0]-1] >= '0' && name[loc[0]-1] <= '9' {
			continue
		}
		if loc[1] < len(name) && name[loc[1]] >= '0' && name[loc[1]] <= '9' {
			continue
		}
		parts := [3]string{
			name[loc[2]:loc[3]],
			name[loc[4]:loc[5]],
			name[loc[6]:loc[7]],
		}
		shapeOK := (len(parts[0]) == 2 && len(parts[2]) == 2) ||
			(len(parts[0]) == 4 && len(parts[2]) == 2) ||
			(len(parts[0]) == 2 && len(parts[2]) == 4)
		if shapeOK && conflict(parts) {
			return true
		}
	}

	// Compact dates: a bare 160520 token, or glued to a word/site as
	// in BrazzersExxtra160520. A hex-hash-like token is not treated
	// as a word prefix, so hash names do not trigger this by chance.
	aliases := map[string]bool{}
	for _, a := range siteAliases(sc) {
		aliases[a] = true
	}
	for _, tok := range normTokens(name) {
		for _, n := range []int{6, 8} {
			if len(tok) < n {
				continue
			}
			cand := tok[len(tok)-n:]
			if !allDigits(cand) {
				continue
			}
			if prefix := tok[:len(tok)-n]; prefix != "" {
				wordLike := aliases[prefix]
				for i := 0; i < len(prefix) && !wordLike; i++ {
					// Letters beyond hex a-f make it a word, not a hash.
					wordLike = prefix[i] >= 'g' && prefix[i] <= 'z'
				}
				if !wordLike || !allDigits(cand) {
					continue
				}
				// The prefix itself must be letters (a site/word),
				// not the tail of a longer number or hash.
				letters := true
				for i := 0; i < len(prefix); i++ {
					if prefix[i] < 'a' || prefix[i] > 'z' {
						letters = false
						break
					}
				}
				if !letters && !aliases[prefix] {
					continue
				}
			}
			var parts [3]string
			if n == 6 {
				parts = [3]string{cand[0:2], cand[2:4], cand[4:6]}
			} else if conflict([3]string{cand[0:4], cand[4:6], cand[6:8]}) ||
				conflict([3]string{cand[0:2], cand[2:4], cand[4:8]}) {
				return true
			} else {
				continue
			}
			if conflict(parts) {
				return true
			}
		}
	}
	return false
}

// siteAliases: compact site name forms (short name, full name, parent
// before ":", spaces/punctuation removed, common suffixes stripped).
func siteAliases(sc Scene) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(s string) {
		s = normKey(s)
		if len(s) >= 3 && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, raw := range []string{sc.SiteShort, sc.Site} {
		add(raw)
		if i := strings.Index(raw, ":"); i > 0 {
			add(raw[:i])
		}
		// drop trailing network/com suffix words, e.g. "Brazzers Network"
		toks := normTokens(raw)
		for len(toks) > 1 {
			last := toks[len(toks)-1]
			if last == "network" || last == "com" || last == "xxx" || last == "official" {
				toks = toks[:len(toks)-1]
				add(strings.Join(toks, ""))
			} else {
				break
			}
		}
	}
	return out
}

func siteDisplay(sc Scene) string {
	return strings.TrimSpace(firstNonEmpty(sc.SiteShort, sc.Site))
}

// ---------- match scoring ----------
// scoreMatch: normalized code exact hit (100) > title coverage (<=60)
// > performer (<=35) > date (20) > site (15); collection packs and
// other-code names are penalized. Resolution/subtitle never affect
// the match score, only sort order.
func scoreMatch(sc Scene, codes []string, name, context string) int {
	hay := normKey(name + " " + context)
	if hay == "" {
		return 0
	}
	score := 0
	if codeHit(sc, codes, hay) {
		score += 25 // code only ranks candidates, never matches alone
	}
	score += titleScore(sc.Title, hay)
	score += performerScore(sc.Performers, hay)
	for _, dv := range dateVariants(sc.Date) {
		if strings.Contains(hay, dv) {
			score += 20
			break
		}
	}
	siteHit := false
	for _, a := range siteAliases(sc) {
		if len(a) >= 4 && strings.Contains(hay, a) {
			siteHit = true
			break
		}
	}
	if siteHit {
		score += 15
	}
	score -= matchPenalty(sc, codes, name)
	return score
}

// codeHit: any derived code in compact form, or site-alias + an
// accepted-order date variant (covers vixen.26.09.29 = Vixen 26 09 29
// = vixen-26-09-29 = vixen 09.29.26, but not a permuted date such
// as 29.09.26 for that scene).
// phraseCodes are search phrases deriveCodes adds (site +
// first performer, site + title). They are search terms, NOT
// identity codes: site+performer alone must never count as a
// strong combination (user 2027-01-02: Blacked + Emiri Momota
// matched a different-title, dateless resource). Site+title
// is covered by the title-exact rule itself.
func phraseCodes(sc Scene) map[string]bool {
	out := map[string]bool{}
	site := firstNonEmpty(sc.SiteShort, sc.Site)
	if site != "" && len(sc.Performers) > 0 {
		out[normKey(site+" "+sc.Performers[0])] = true
	}
	if site != "" && sc.Title != "" {
		out[normKey(site+" "+sc.Title)] = true
	}
	return out
}

func codeHit(sc Scene, codes []string, hay string) bool {
	phrases := phraseCodes(sc)
	for _, c := range codes {
		if k := normKey(c); len(k) >= 6 && !phrases[k] && strings.Contains(hay, k) {
			return true
		}
	}
	for _, a := range siteAliases(sc) {
		if len(a) < 3 {
			continue
		}
		for _, dv := range dateVariants(sc.Date) {
			if strings.Contains(hay, a+dv) {
				return true
			}
		}
	}
	return false
}

// titleScore tiers by token coverage of the scene title.
func titleScore(title, hay string) int {
	tokens := titleTokens(title)
	if len(tokens) == 0 {
		return 0
	}
	hit := 0
	for _, t := range tokens {
		if strings.Contains(hay, t) {
			hit++
		}
	}
	if hit == 0 {
		return 0
	}
	cov := float64(hit) / float64(len(tokens))
	switch {
	case cov >= 0.8:
		return 60
	case cov >= 0.6:
		return 50
	case cov >= 0.4:
		return 38
	case cov >= 0.25:
		return 24
	default:
		return 10
	}
}

// performerScore: full name / first+last (middle name omitted) 25,
// reversed order 22, surname only 12, first name only 6. A second
// matching performer adds half, capped at 35.
func deletionVariants(tok string) []string {
	if len(tok) < 5 {
		return nil
	}
	out := []string{}
	for i := 0; i < len(tok); i++ {
		out = append(out, tok[:i]+tok[i+1:])
	}
	return out
}

func performerScore(performers []string, hay string) int {
	scores := []int{}
	for _, p := range performers {
		toks := normTokens(p)
		if len(toks) == 0 {
			continue
		}
		best := 0
		full := strings.Join(toks, "")
		if len(full) >= 4 && strings.Contains(hay, full) {
			best = 25
		}
		if len(toks) >= 2 {
			first, last := toks[0], toks[len(toks)-1]
			if best < 25 && strings.Contains(hay, first+last) {
				best = 25 // middle name omitted
			}
			// Prefix dropped: Hotwife Heidi Haze named Heidi
			// Haze — any two-token run of the full name counts.
			for i := 0; i+1 < len(toks) && best < 25; i++ {
				if strings.Contains(hay, toks[i]+toks[i+1]) {
					best = 25
				}
			}
			// Last name truncated: Ellie Taylor named Ellie Tay.
			if best < 22 && len(first) >= 3 && len(last) > 3 &&
				strings.Contains(hay, first+last[:3]) {
				best = 22
			}
			// Spelling variants (Charlie/Charli, Rachael/Rachel):
			// a one-letter deletion of first or last glued to
			// the other token counts as named.
			if best < 22 {
				for _, v := range deletionVariants(first) {
					if strings.Contains(hay, v+last) {
						best = 22
					}
				}
				for _, v := range deletionVariants(last) {
					if strings.Contains(hay, first+v) {
						best = 22
					}
				}
				// Insertion variant: scene Charli named
				// Charlie (one extra letter before the
				// surname), the reverse of a deletion.
				if best < 22 && len(first) >= 4 {
					for i := 0; i <= len(first) && best < 22; i++ {
						re := regexp.MustCompile(regexp.QuoteMeta(first[:i]) +
							".?" + regexp.QuoteMeta(first[i:]+last))
						if re.MatchString(hay) {
							best = 22
						}
					}
				}
			}
			if best < 22 && strings.Contains(hay, last+first) {
				best = 22 // reversed order
			}
			if best < 12 && len(last) >= 4 && strings.Contains(hay, last) {
				best = 12
			}
			if best < 6 && len(first) >= 4 && strings.Contains(hay, first) {
				best = 6
			}
		}
		if best > 0 {
			scores = append(scores, best)
		}
	}
	if len(scores) == 0 {
		return 0
	}
	top, second := 0, 0
	for _, s := range scores {
		if s > top {
			second = top
			top = s
		} else if s > second {
			second = s
		}
	}
	total := top + second/2
	if total > 35 {
		total = 35
	}
	return total
}

var (
	collectionRe = regexp.MustCompile(`(?i)collection|mega\s*pack|complete\s*pack|bundle|合集|全集|打包|多部合`)
	otherCodeRe  = regexp.MustCompile(`(?i)\b([a-z]{2,10})[-_ ](\d{2,5})\b`)
	otherDateRe  = regexp.MustCompile(`(?i)([a-z]{3,})[.\-_ ](\d{2})[.\-_ ](\d{2})[.\-_ ](\d{2})\b`)
)

// matchPenalty looks at the resource NAME only (context may contain
// neighbouring items): collection/multi-scene packs and names carrying
// a different code or a different site-date are clearly not this scene.
// A permuted date (16.05.20 for a 2020-05-16 scene) is another
// scene's code, so it is penalized heavily enough that site/title/
// performer token overlap cannot keep it; anchorScore shares this
// path, so AvGood detail-link picking rejects it too.
func matchPenalty(sc Scene, codes []string, name string) int {
	penalty := 0
	if dateOrderConflict(sc, name) {
		// Above the maximum positive score (code+title+performer+
		// date+site), so token overlap can never rescue it.
		penalty += 240
	}
	if collectionRe.MatchString(name) {
		penalty += 60
	}
	own := map[string]bool{}
	for _, c := range codes {
		own[normKey(c)] = true
	}
	for _, a := range siteAliases(sc) {
		for _, dv := range dateVariants(sc.Date) {
			own[a+dv] = true
		}
	}
	ownWords := map[string]bool{}
	for _, p := range sc.Performers {
		for _, t := range normTokens(p) {
			ownWords[t] = true
		}
	}
	for _, t := range titleTokens(sc.Title) {
		ownWords[t] = true
	}
	for _, a := range siteAliases(sc) {
		ownWords[a] = true
	}
	for _, m := range otherCodeRe.FindAllStringSubmatch(name, -1) {
		k := normKey(m[1] + m[2])
		if own[k] || ownWords[strings.ToLower(m[1])] {
			continue // e.g. "Jane Doe 2021" is a year, not another code
		}
		// ignore quality-ish tokens like "web 1080" handled by length,
		// and dates written as words are covered below
		if len(m[1]) >= 2 && len(m[2]) >= 3 {
			penalty += 60
			break
		}
	}
	if penalty == 0 {
		aliases := map[string]bool{}
		for _, a := range siteAliases(sc) {
			aliases[a] = true
		}
		for _, m := range otherDateRe.FindAllStringSubmatch(name, -1) {
			if aliases[normKey(m[1])] && !own[normKey(m[1])+m[2]+m[3]+m[4]] {
				penalty += 60
				break
			}
		}
	}
	return penalty
}

func scoreResource(sc Scene, codes []string, r Resource) int {
	return scoreMatch(sc, codes, r.Name, r.Context)
}

// keepResource: threshold stays strict （宁缺毋滥） for counting a hit
// as matched. Below it the hit is no longer dropped: it is listed
// as a red mismatch row with reasons (user, 2026-12-29: 找到 1 条
// 不匹配也要列出来说明为什么), unless a strong combination still
// verifies it ok (e.g. site+date exact scores only 35).
func keepResource(score int) bool { return score >= 40 }

// matchedResource reports whether a hit counts as this scene's
// resource: detail-page table, score at/above threshold, or a
// strong combination verified ok despite a low score.
func matchedResource(sc Scene, codes []string, r Resource) bool {
	if r.Detail || r.Imported || r.Uploaded {
		return true
	}
	st, _ := verifyMatch(sc, codes, []string{r.Name})
	if st == "mismatch" {
		// No strong combination (title exact / site+date /
		// performer+title / performer+date):
		// partial title words + performer + site piling past
		// the score threshold is still not this scene.
		return false
	}
	if st == "ok" {
		return true
	}
	return keepResource(scoreResource(sc, codes, r))
}

// lowScoreMismatchReasons explains, signal by signal, why a
// below-threshold hit did not match, for the red badge on the
// listed row. verifyMatch only names explicit conflicts; a merely
// unrelated name needs the missing signals spelled out.
func lowScoreMismatchReasons(sc Scene, codes []string, r Resource) []string {
	if strings.HasPrefix(r.Name, "未命名资源") {
		return []string{"资源名缺失，无法核对片名/番号"}
	}
	hay := normKey(r.Name)
	reasons := []string{}
	if cov := titleCoverage(sc.Title, hay); cov >= 0 && cov < 0.5 {
		reasons = append(reasons, "片名不一致")
	} else if cov >= 0 && cov < 1 {
		reasons = append(reasons, "片名未完整对上")
	}
	if len(sc.Performers) > 0 && performerScore(sc.Performers, hay) == 0 {
		reasons = append(reasons, "演员未对上")
	}
	siteOK := false
	for _, a := range siteAliases(sc) {
		if len(a) >= 4 && strings.Contains(hay, a) {
			siteOK = true
		}
	}
	if len(siteAliases(sc)) > 0 && !siteOK {
		reasons = append(reasons, "片商未对上")
	}
	if sc.Date != "" {
		dateOK := false
		for _, dv := range dateVariants(sc.Date) {
			if strings.Contains(hay, dv) {
				dateOK = true
			}
		}
		if !dateOK {
			reasons = append(reasons, "日期未对上")
		}
	}
	if len(codes) > 0 && !exactDetailMatch(sc, codes, r.Name) {
		reasons = append(reasons, "番号未对上")
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "未对上强组合（片商+日期/完整片名/演员+片名/演员+日期）")
	}
	return reasons
}

// anchorScore ranks detail-page links with the same matching rules.
func anchorScore(sc Scene, codes []string, a anchor) int {
	return scoreMatch(sc, codes, a.Text, a.URL)
}

// ---------- search terms per source naming style ----------
var (
	dotCodeRe   = regexp.MustCompile(`^\S+\.\d{2}\.\d{2}\.\d{2}$`)
	spaceCodeRe = regexp.MustCompile(`^\S+ \d{2} \d{2} \d{2}$`)
	jpCodeOnly  = regexp.MustCompile(`^[A-Z]{2,10}-\d{2,5}$`)
)

func findCode(codes []string, re *regexp.Regexp) string {
	for _, c := range codes {
		if re.MatchString(c) {
			return c
		}
	}
	return ""
}

func jpCodes(codes []string) []string {
	out := []string{}
	for _, c := range codes {
		if jpCodeOnly.MatchString(c) {
			out = append(out, c)
		}
	}
	return out
}

type termBuilder struct{ terms []string }

func (b *termBuilder) add(x string) {
	x = spaceRe.ReplaceAllString(strings.TrimSpace(x), " ")
	if x == "" {
		return
	}
	for _, t := range b.terms {
		if strings.EqualFold(t, x) {
			return
		}
	}
	b.terms = append(b.terms, x)
}

func (b *termBuilder) cap(n int) []string {
	if len(b.terms) > n {
		return b.terms[:n]
	}
	return b.terms
}

func firstPerformer(sc Scene) string {
	if len(sc.Performers) > 0 {
		return strings.TrimSpace(sc.Performers[0])
	}
	return ""
}

// Search terms are not hardcoded per source: TPS has no built-in
// resource sources; every uploaded plugin searches with its own
// keyword_templates. See pluginKeywords.

func isWesternScene(sc Scene, codes []string) bool {
	return findCode(codes, jpCodeOnly) == "" && findCode(codes, dotCodeRe) != ""
}

// ---------- exact detail-page matching ----------
// Detail pages are entered only when the result name matches this
// scene exactly (normalized comparison): the scene code in correct
// date order, or the full title. Every exact match is entered (cap
// maxExactDetailPages); merely similar results are not entered at
// all, so a search page listing several copies of the same scene
// yields magnets from each of them.
const maxExactDetailPages = 10

// containsExactCode: compact code inside compact haystack, not as
// part of a longer code: a digit right after means a different code
// (ABC123 vs ABC1234), a letter/digit right before means the match
// is the tail of another word/code (SIS123 inside SSIS123). A letter
// right after is fine: resource names glue performer/title straight
// onto the code (BrazzersExxtra200516Valentina...).
func containsExactCode(hay, code string) bool {
	if len(code) < 5 {
		return false
	}
	for from := 0; ; {
		i := strings.Index(hay[from:], code)
		if i < 0 {
			return false
		}
		i += from
		beforeOK := i == 0 || hay[i-1] < 'a' || hay[i-1] > 'z'
		// normKey output is [a-z0-9] only, so "before" is a letter
		// exactly when it is in a-z; digits before are also a tail.
		if i > 0 && hay[i-1] >= '0' && hay[i-1] <= '9' {
			beforeOK = false
		}
		after := i + len(code)
		afterOK := after >= len(hay) || hay[after] < '0' || hay[after] > '9'
		if beforeOK && afterOK {
			return true
		}
		from = i + 1
	}
}

// exactDetailMatch reports whether a search-result name is this
// scene, exactly: code hit in correct date order (full derived code
// or site alias + accepted-order date), or the full title (compact
// title contained, or every meaningful title token present).
// Permuted dates, collection packs and other-code names never match.
func exactDetailMatch(sc Scene, codes []string, name string) bool {
	if name == "" || dateOrderConflict(sc, name) || collectionRe.MatchString(name) {
		return false
	}
	hay := normKey(name)
	if hay == "" {
		return false
	}
	phrases := phraseCodes(sc)
	for _, c := range codes {
		if k := normKey(c); !phrases[k] && containsExactCode(hay, k) {
			return true
		}
	}
	for _, a := range siteAliases(sc) {
		if len(a) < 3 {
			continue
		}
		for _, dv := range dateVariants(sc.Date) {
			if containsExactCode(hay, a+dv) {
				return true
			}
		}
	}
	if tk := normKey(sc.Title); len(tk) >= 6 && strings.Contains(hay, tk) {
		return true
	}
	tokens := titleTokens(sc.Title)
	if len(tokens) >= 2 {
		for _, t := range tokens {
			if !strings.Contains(hay, t) {
				return false
			}
		}
		return true
	}
	return false
}

// ---------- post-fetch verification ----------
// verifyResource re-checks a fetched resource against the target
// scene by NAME (and, after preview, by unpacked file names):
// ok / mismatch / unknown + human reasons. Detail-page tables list
// other scenes of the same site/performer; those stay downloadable
// but are marked red with why they do not match.
var (
	imagePackRe = regexp.MustCompile(`(?i)imageset|image\s*set|photo\s*set|写真|图片包|图包`)
	// explicit separated date in a name, any order
	nameDateRe = regexp.MustCompile(`(\d{2,4})[.\\-_ /](\d{2})[.\\-_ /](\d{2,4})`)
)

var bracketEuroDateRe = regexp.MustCompile(`\((\d{1,2})\.(\d{1,2})\.(\d{2}|20\d{2})\)`)

// explicitNameDates returns ISO dates a name explicitly carries,
// interpreting YY.MM.DD / YYYY.MM.DD / MM.DD.YY(YY) / DD.MM.YYYY
// (AvGood display names use DD.MM.YYYY, e.g. 16.05.2020).
func explicitNameDates(name string) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(y, mo, d string) {
		if len(y) == 2 {
			y = "20" + y
		}
		mi, di := atoi2(mo), atoi2(d)
		if mi < 1 || mi > 12 || di < 1 || di > 31 {
			return
		}
		iso := y + "-" + mo + "-" + d
		if !seen[iso] {
			seen[iso] = true
			out = append(out, iso)
		}
	}
	// Bracketed dates carry BOTH readings and the scene
	// decides (user, 2027-01-02): "(16.06.26)" is DD.MM.YY
	// 2026-06-16, but "[Bellesa] Sky Pierce Episode 211
	// (26.10.23)" is YY.MM.DD 2026-10-23 — reading it only
	// as DD.MM.YY invented 2023-10-26 and vetoed the real
	// scene. A reading that matches nothing is harmless:
	// site/title/performer must still corroborate.
	for _, m := range bracketEuroDateRe.FindAllStringSubmatch(name, -1) {
		add(m[3], pad2(m[2]), pad2(m[1])) // DD.MM.YY(YY)
		if len(m[3]) == 2 {
			add(m[1], pad2(m[2]), pad2(m[3])) // YY.MM.DD
		}
	}
	name = bracketEuroDateRe.ReplaceAllString(name, " ")
	for _, m := range nameDateRe.FindAllStringSubmatch(name, -1) {
		a, b, c := m[1], m[2], m[3]
		switch {
		case len(a) == 4: // YYYY.MM.DD
			add(a, b, c)
		case len(c) == 4:
			// DD.MM.YYYY (16.05.2020) or MM.DD.YYYY (05.16.2020):
			// pick the reading with a valid month; both if ambiguous
			// only when one equals nothing else—prefer DD.MM.
			if atoi2(b) >= 1 && atoi2(b) <= 12 && atoi2(a) > 12 {
				add(c, b, a)
			} else if atoi2(a) >= 1 && atoi2(a) <= 12 && atoi2(b) > 12 {
				add(c, a, b)
			} else {
				add(c, b, a) // DD.MM.YYYY default
			}
		default: // YY.MM.DD code order
			add(a, b, c)
		}
	}
	return out
}

func atoi2(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return -1
		}
		n = n*10 + int(s[i]-'0')
	}
	return n
}

func titleCoverage(title, hay string) float64 {
	toks := titleTokens(title)
	if len(toks) == 0 {
		return -1
	}
	hit := 0
	for _, t := range toks {
		if strings.Contains(hay, t) {
			hit++
		}
	}
	return float64(hit) / float64(len(toks))
}

// titleOnlyConflict reports an explicit identity conflict in a
// name whose title matches exactly: a different site in the
// structured Site.Date / [Site] prefix, or a performer segment
// before the title naming nobody in this scene (Anilos Stefania
// Good Time Girl is not the Helina Dream scene of the same
// title). Same-title scenes are common, so an exact title alone
// must not override those conflicts; a corroborating strong
// combination (site+date, performer, exact code, scene id) still
// can, since performer lists are sometimes incomplete.
func titleOnlyConflict(sc Scene, names []string) string {
	aliases := siteAliases(sc)
	aliasSet := map[string]bool{}
	for _, a := range aliases {
		aliasSet[a] = true
	}
	perfTokens := map[string]bool{}
	for _, perf := range sc.Performers {
		for _, tok := range normTokens(perf) {
			if len(tok) >= 3 {
				perfTokens[tok] = true
			}
		}
	}
	titleToks := normTokens(sc.Title)
	if len(titleToks) == 0 {
		return ""
	}
	for _, name := range names {
		id := guessRSSIdentity(name)
		// Structured site prefix (western Site.YY.MM.DD or
		// [Site]) naming a different site conflicts. Dash
		// prefixes are not trusted this far: the segment
		// before a dash can be a performer or series.
		if id.Site != "" && (rssWesternRe.MatchString(name) || rssBracketRe.MatchString(name)) {
			siteKey := normKey(id.Site)
			siteMatch := false
			for _, a := range aliases {
				if a == siteKey || strings.Contains(a, siteKey) || strings.Contains(siteKey, a) {
					siteMatch = true
				}
			}
			if len(aliases) > 0 && !siteMatch {
				return "片商不一致"
			}
		}
		if len(sc.Performers) == 0 {
			continue
		}
		words := normTokens(id.Title)
		// Locate the title token sequence; words before it are
		// the site/performer segment.
		at := -1
		for i := 0; i+len(titleToks) <= len(words); i++ {
			ok := true
			for j, tok := range titleToks {
				if words[i+j] != tok {
					ok = false
					break
				}
			}
			if ok {
				at = i
				break
			}
		}
		if at <= 0 {
			continue
		}
		segment := []string{}
		for _, tok := range words[:at] {
			if stopTokens[tok] || aliasSet[tok] || allDigits(tok) || len(tok) < 3 {
				continue
			}
			// Site words glued or split (girls out west) and
			// quality tags are not a performer segment.
			siteWord := false
			for _, a := range aliases {
				if strings.Contains(a, tok) {
					siteWord = true
				}
			}
			if !siteWord {
				segment = append(segment, tok)
			}
		}
		if len(segment) == 0 {
			continue
		}
		for _, tok := range segment {
			if perfTokens[tok] {
				segment = nil
				break
			}
		}
		if len(segment) > 0 {
			return "演员不一致"
		}
	}
	return ""
}

// verifyMatch: names is resource name plus (after preview) file
// names. TPDB scene identity is site+date+title+performers jointly;
// any one strong combination matching exactly is enough to call it
// the same scene:
//   - title alone, fully matching, only with no explicit
//     site/performer/date conflict in the name (same-title
//     scenes by other performers/sites exist);
//   - site + date alone, both exact (correct date order);
//   - performer + title; performer + site + date; performer + date.
//   - A code / hash / sku / external_id / slug alone never
//     matches (user, 2027-01-02: 番号/编码完全对上这一条去掉);
//     it only helps find candidates and rank them.
//
// A missing performer never mismatches by itself (site+date+title
// names are common); 演员不一致 is only noted when the title also
// fails. Title coverage <50% only counts as 片名不一致 when no
// strong combination hits. Explicit conflicts (permuted/other date,
// other JP code, collection/image pack) still mark mismatch.
//
// A TPDB scene hash, sku, external_id or origin slug in the
// name is not a match on its own either.
// Director name, filename duration close to the scene duration, and
// single-main-video preview structure are auxiliary only: they add
// points toward ok but never mismatch alone (a wildly different
// duration is noted as 时长不一致 only alongside other reasons).
// dateOffByOne: two ISO dates exactly one day apart.
func dateOffByOne(a, b string) bool {
	pa, err1 := time.Parse("2006-01-02", a)
	pb, err2 := time.Parse("2006-01-02", b)
	if err1 != nil || err2 != nil {
		return false
	}
	d := pa.Sub(pb)
	return d == 24*time.Hour || d == -24*time.Hour
}

// performerVariantNamed reports whether a scene performer is
// named in the resource only through a name variant: spelling
// variant (Charlie/Charli, Maitland/Maiitland), truncated last
// name (Ellie Tay), extra middle name (Silvia Sylvia Saige),
// or a different/extra surname after the exact first name
// (Megan Longoria for Megan Murkovski, Kate Vixen / Taylor
// Vixxen for the mononyms Kate / Taylor). Such matches are
// labelled 演员名不全 and sorted last among the matched
// (user, 2027-01-02). An exact full / first+last / two-token
// run name is not a variant; a merely absent performer is not
// a variant either.
func performerVariantNamed(sc Scene, names []string, hay string) bool {
	titleToks := map[string]bool{}
	for _, t := range normTokens(sc.Title) {
		titleToks[t] = true
	}
	perfToks := map[string]bool{}
	for _, perf := range sc.Performers {
		for _, t := range normTokens(perf) {
			perfToks[t] = true
		}
	}
	words := normTokens(strings.Join(names, " "))
	for _, perf := range sc.Performers {
		toks := normTokens(perf)
		if len(toks) == 0 {
			continue
		}
		exact := strings.Contains(hay, strings.Join(toks, ""))
		if len(toks) >= 2 && strings.Contains(hay, toks[0]+toks[len(toks)-1]) {
			exact = true
		}
		for i := 0; i+1 < len(toks); i++ {
			if strings.Contains(hay, toks[i]+toks[i+1]) {
				exact = true
			}
		}
		if exact && len(toks) >= 2 {
			continue
		}
		// Extra/different surname right after the exact first
		// name: "Kate Vixen", "Taylor Vixxen", "Megan
		// Longoria" (scene: Kate, Taylor, Megan Murkovski).
		for i, w := range words {
			if w != toks[0] || i+1 >= len(words) {
				continue
			}
			next := words[i+1]
			if len(next) >= 3 && !perfToks[next] && !titleToks[next] &&
				!stopTokens[next] && !allDigits(next) && next != "and" {
				// Only when the scene surname itself is
				// absent (mononym or different surname).
				if len(toks) == 1 || !strings.Contains(hay, toks[len(toks)-1]) {
					return true
				}
			}
		}
		if exact {
			continue // mononym named exactly, no extra surname
		}
		if performerScore([]string{perf}, hay) >= 22 {
			return true // spelling variant / truncation / extra middle
		}
	}
	return false
}

var episodePerformerRe = regexp.MustCompile(`(?i)\bepisode\s+(\d{1,4})\s+([A-Za-z][A-Za-z'’.-]*(?:\s+[A-Za-z][A-Za-z'’.-]*){0,2})`)

// episodePerformerName reads "Episode 478 Sakura Lin" out of a
// resource name: LANewGirl-style names carry episode number +
// performer where other sites carry the title, and the TPDB
// title is "Ep478 Sakura Lin Shot" (user, 2027-01-02).
func episodePerformerName(names []string) (string, string) {
	for _, n := range names {
		if m := episodePerformerRe.FindStringSubmatch(n); m != nil {
			name := strings.TrimSpace(m[2])
			// Drop trailing quality/release words the regex
			// may have eaten ("Sakura Lin XXX").
			words := strings.Fields(name)
			for len(words) > 1 && rssQualityRe.MatchString(words[len(words)-1]) {
				words = words[:len(words)-1]
			}
			return m[1], strings.Join(words, " ")
		}
	}
	return "", ""
}

// sitePrefixNote: the structured site in the name is a prefix
// of the scene's site ("[Bellesa] …" for Bellesa Blind Date).
// That is the same brand written short, not a different site:
// it counts as the site matching, labelled 片商不全 and
// sorted last among the matched (user, 2027-01-02).
func sitePrefixNote(sc Scene, names []string) bool {
	for _, name := range names {
		id := guessRSSIdentity(name)
		if id.Site == "" {
			continue
		}
		k := normKey(id.Site)
		if len(k) < 4 {
			continue
		}
		for _, a := range siteAliases(sc) {
			if a != k && strings.HasPrefix(a, k) {
				return true
			}
		}
	}
	return false
}

func verifyMatch(sc Scene, codes []string, names []string) (string, []string) {
	st, reasons, _ := verifyMatchDetail(sc, codes, names)
	return st, reasons
}

// verifyMatchDetail is verifyMatch plus, on an ok verdict, a
// plain-words name of the rule that matched — 第几条组合规则
// and/or 弱匹配第几条 — for 测试匹配 (user, 2027-01-02:
// 测试匹配要说明到第几条规则匹配成功).
func verifyMatchDetail(sc Scene, codes []string, names []string) (string, []string, string) {
	joined := strings.Join(names, " ")
	hay := normKey(joined)
	if hay == "" || strings.HasPrefix(joined, "未命名资源") {
		return "unknown", nil, ""
	}
	cfg := loadMatchRules()
	reasons := []string{}
	addReason := func(r string) {
		for _, x := range reasons {
			if x == r {
				return
			}
		}
		reasons = append(reasons, r)
	}
	if collectionRe.MatchString(joined) {
		addReason("合集/打包")
	}
	if imagePackRe.MatchString(joined) {
		addReason("图片包")
	}
	// explicit date(s) in names vs scene date
	dateOK, dateBad, dateSwapped, dateNear := false, false, false, false
	dateNearNote := ""
	dateFarDays := 0
	if m := isoDateRe.FindStringSubmatch(sc.Date); m != nil {
		target := m[1] + "-" + m[2] + "-" + m[3]
		swapped := m[1] + "-" + m[3] + "-" + m[2]
		for _, n := range names {
			for _, d := range explicitNameDates(n) {
				if d == target {
					dateOK = true
				} else {
					dateBad = true
					if d == swapped && m[2] != m[3] {
						dateSwapped = true
					}
					if pd, err1 := time.Parse("2006-01-02", d); err1 == nil {
						if pt, err2 := time.Parse("2006-01-02", target); err2 == nil {
							days := int(pd.Sub(pt).Hours() / 24)
							abs := days
							if abs < 0 {
								abs = -abs
							}
							// LANewGirl names run 1-2 days
							// ahead of the TPDB date
							// (Episode 478 Sakura Lin named
							// 26 11 10, scene 2026-11-12):
							// labelled 日期早一天/早两天,
							// sorted last among the matched
							// (user, 2027-01-02).
							if abs == 1 || abs == 2 {
								dateNear = true
								dayWord := "一天"
								if abs == 2 {
									dayWord = "两天"
								}
								if days < 0 {
									dateNearNote = "日期早" + dayWord
								} else {
									dateNearNote = "日期晚" + dayWord
								}
							} else if abs > 2 && (dateFarDays == 0 || abs < dateFarDays) {
								dateFarDays = abs
							}
						}
					}
				}
			}
			if dateOrderConflict(sc, n) {
				dateBad = true
			}
		}
	}
	codeOK := false
	for _, n := range names {
		if exactDetailMatch(sc, codes, n) {
			codeOK = true
		}
	}
	cov := titleCoverage(sc.Title, hay)
	perf := performerScore(sc.Performers, hay)
	// strong-combination signals
	titleExact := cov == 1 || (len(normKey(sc.Title)) >= 6 && strings.Contains(hay, normKey(sc.Title)))
	siteOK := false
	for _, a := range siteAliases(sc) {
		if len(a) >= 4 && strings.Contains(hay, a) {
			siteOK = true
		}
	}
	siteShort := false
	if !siteOK && sitePrefixNote(sc, names) {
		// "[Bellesa]" for Bellesa Blind Date: same brand
		// written short — site counts, labelled 片商不全,
		// unless that weak match's own switch is off, in
		// which case it is a site mismatch like any other
		// (user, 2027-01-02: 每一个单独一个开关).
		if cfg.siteIncompleteOn() {
			siteOK, siteShort = true, true
		} else {
			addReason("片商不一致")
		}
	}
	if !dateOK && siteOK {
		// compact accepted-order date glued to the site code,
		// e.g. BrazzersExxtra200516 / brazzersexxtra.20.05.16
		for _, dv := range dateVariants(sc.Date) {
			if strings.Contains(hay, dv) {
				dateOK = true
			}
		}
	}
	// Performer combinations need EVERY scene performer named
	// (user, 2027-01-02: 多个演员的话要多个演员都匹配上).
	// One of two performers plus a partial title is another
	// scene sharing that performer; site+date / exact title /
	// the combinations above can still corroborate on their own, so
	// a missing performer alone still never mismatches.
	namedPerf := 0
	for _, p := range sc.Performers {
		if performerScore([]string{p}, hay) >= 22 {
			namedPerf++
		}
	}
	perfOK := len(sc.Performers) > 0 && namedPerf == len(sc.Performers)
	// auxiliary signals (points only, never mismatch alone)
	aux := 0
	if performerScore(sc.Directors, hay) >= 22 {
		aux++ // director name matches
	}
	durFar := false
	if sc.Duration > 0 {
		if d := nameDurationSec(joined); d > 0 {
			ratio := float64(d) / float64(sc.Duration)
			if ratio >= 0.85 && ratio <= 1.15 {
				aux++
			} else if ratio < 0.5 || ratio > 2 {
				durFar = true
			}
		}
	}
	videos, images := fileStructure(names)
	if videos >= 1 && videos <= 2 && images <= 2 && len(names) > 1 {
		aux++ // single main video structure (name + its file)
	}
	if videos >= 3 {
		addReason("合集/打包")
	}
	if videos == 0 && images >= 3 {
		addReason("图片包")
	}
	// Combination rules are user-customizable (user,
	// 2027-01-02): tag combinations auto-generated and
	// sorted, order/toggles/mode editable in 设置 → 插件 →
	// 资源匹配逻辑. Defaults are his agreed 11 combinations;
	// site+performers is a weak exception (unique cast),
	// outside the ordering, decided in matchRSSScene.
	// Month/day written swapped in the resource name
	// (24.11.12 for a 2024-12-11 scene) is a naming typo, not
	// a different scene, when title, site and a named
	// performer all match exactly (user, 2027-01-02). Like
	// 日期差一天 it is labelled and sorted last among the
	// matched (user, 2027-01-02: 月日写反也排已匹配最后，
	// 写明原因标签）.
	swappedAccepted := false
	// 月日写反 and 日期差 (early/late 1-2 days) are separate
	// switches: turning one off must not disable the other.
	if ((cfg.SwappedDate && dateSwapped) || (cfg.dateDiffOn() && dateNear)) && !dateOK && siteOK &&
		(titleExact || cov >= 0.5) {
		// Corroboration: a named scene performer, or the
		// Episode-number performer carried in the title
		// (Phoebe Kalib, whose scene performer is Elle).
		_, epName := episodePerformerName(names)
		perfNamed := namedPerf >= 1 || (epName != "" && strings.Contains(hay, normKey(epName)))
		if !perfNamed {
			for _, p := range sc.Performers {
				toks := normTokens(p)
				if len(toks) >= 2 && strings.Contains(hay, toks[0]) &&
					strings.Contains(hay, toks[len(toks)-1]) {
					perfNamed = true
				}
			}
		}
		if perfNamed {
			dateOK, dateBad = true, false
			swappedAccepted = dateSwapped
		}
	}
	// Episode performer written differently from the scene's
	// performer list (Ep Mira Luv / Mira Luv, Elle / Phoebe
	// Kalib) is 演员名不全, like other name variants.
	epVariant := false
	if _, epName := episodePerformerName(names); epName != "" {
		exact := false
		for _, perf := range sc.Performers {
			if normKey(perf) == normKey(epName) {
				exact = true
			}
		}
		if !exact && strings.Contains(normKey(sc.Title), normKey(epName)) {
			epVariant = true
		}
	}
	perfVariant := performerVariantNamed(sc, names, hay) || epVariant
	if perfVariant && !cfg.performerIncompleteOn() {
		// 演员名不全 switch off: a variant/truncated/extra-
		// surname performer name no longer counts as that
		// performer, even if site+date alone would hit.
		addReason("演员不一致")
	}
	matchNote := ""
	{
		parts := []string{}
		if swappedAccepted {
			parts = append(parts, "月日写反")
		}
		if cfg.dateDiffOn() && dateNear && dateNearNote != "" && dateOK {
			parts = append(parts, dateNearNote)
		}
		if perfVariant && cfg.performerIncompleteOn() {
			parts = append(parts, "演员名不全")
		}
		if siteShort && cfg.siteIncompleteOn() {
			parts = append(parts, "片商不全")
		}
		matchNote = strings.Join(parts, "、")
	}
	sig := matchSignals{Site: siteOK, Date: dateOK, Performers: perfOK,
		TitleExact: titleExact, TitleHalf: cov >= 0.5}
	conflict := ""
	if titleExact {
		conflict = titleOnlyConflict(sc, names)
	}
	strong, hitTags, hitIdx := evalMatchRulesAt(cfg, sig, conflict != "")
	if strong {
		// A corroborating combination hit, so the same-title
		// conflict note no longer applies.
		conflict = ""
	}
	comboText := ""
	if strong {
		comboText = comboRuleText(hitIdx, hitTags)
		if matchNote != "" {
			comboText += "；" + weakRuleText(matchNote)
		}
	}
	// Date off by many days but site + title + a named
	// performer all match: the bracket/trailing date is a
	// download or repost date, not the release date (user,
	// 2027-01-02: 日期差多天标题全对也认，排已匹配最后写明）.
	// Title must be exact, or a truncated prefix covering at
	// least 60% ("...Has A Tas", "...Cant Resist Hard").
	// Site written as a different brand but date + exact
	// title + a named performer all match (RickysResort name
	// for a Ricky's Room scene, DigitalPlayground name for a
	// Blockbuster scene): that is this scene under another
	// label, labelled 片商不一致 and sorted last among the
	// matched (user, 2027-01-02). Candidate ambiguity (two
	// scenes tying) is still refused by the caller.
	if cfg.siteMismatchOn() && conflict == "片商不一致" && dateOK && titleExact && namedPerf >= 1 &&
		len(reasons) == 0 {
		note := "片商不一致"
		if perfVariant {
			note += "、演员名不全"
		}
		return "ok", []string{note}, weakRuleText(note)
	}
	// A swapped month/day must not sneak back in as 日期差N天
	// when the 月日写反 switch is off: they are separate switches.
	if cfg.dateDiffOn() && !dateSwapped && dateFarDays > 2 && !dateOK && siteOK && namedPerf >= 1 &&
		(titleExact || cov >= 0.6) && conflict == "" && len(reasons) == 0 {
		note := "日期差" + itoa(dateFarDays) + "天"
		if perfVariant {
			note += "、演员名不全"
		}
		if siteShort {
			note += "、片商不全"
		}
		return "ok", []string{note}, weakRuleText(note)
	}
	// explicit conflicts override a strong hit: a name carrying a
	// different/permuted date is a different scene even if the
	// title words coincide.
	if strong && len(reasons) == 0 && !(dateBad && !dateOK) {
		if matchNote != "" {
			// Matched despite the date being written
			// swapped / one day off: carry the note so
			// the row is labelled 月日写反 / 早/晚一天
			// and sorted last among the matched
			// (user, 2027-01-02).
			return "ok", []string{matchNote}, comboText
		}
		return "ok", nil, comboText
	}
	if dateBad && !dateOK {
		addReason("日期不一致")
	}
	if conflict != "" {
		addReason(conflict)
	}
	if cov >= 0 && cov < 0.5 && !strong {
		addReason("片名不一致")
	}
	if len(sc.Performers) > 0 && perf == 0 && cov >= 0 && cov < 0.5 && !strong {
		addReason("演员不一致")
	}
	if len(sc.Performers) > 1 && namedPerf > 0 && namedPerf < len(sc.Performers) &&
		!strong && !titleExact {
		// Some but not all performers named, and no other
		// strong combination: not this scene.
		addReason("演员不一致")
	}
	if !strong && !dateOK && cov < 0.5 && (siteOK || perf > 0) && len(reasons) == 0 {
		// Site and/or performer alone can be many scenes;
		// without the date or title keywords it does not pin
		// down this one, however high the score piles up.
		addReason("片名不一致")
	}
	// different JP-style code in name
	if jp := jpCodes(codes); len(jp) > 0 && !codeOK {
		for _, m := range otherCodeRe.FindAllStringSubmatch(joined, -1) {
			k := strings.ToUpper(m[1]) + "-" + m[2]
			own := false
			for _, c := range jp {
				if strings.EqualFold(c, k) {
					own = true
				}
			}
			if !own && len(m[2]) >= 3 {
				addReason("番号不一致")
				break
			}
		}
	}
	if durFar && len(reasons) > 0 && !strong {
		addReason("时长不一致")
	}
	if len(reasons) > 0 {
		// order: 番号/日期/片名/演员/时长/合集/图片包
		order := map[string]int{"番号不一致": 0, "日期不一致": 1, "片名不一致": 2, "演员不一致": 3, "片商不一致": 4, "时长不一致": 5, "合集/打包": 6, "图片包": 7}
		for i := 0; i < len(reasons); i++ {
			for j := i + 1; j < len(reasons); j++ {
				if order[reasons[j]] < order[reasons[i]] {
					reasons[i], reasons[j] = reasons[j], reasons[i]
				}
			}
		}
		return "mismatch", reasons, ""
	}
	if strong {
		if matchNote != "" {
			return "ok", []string{matchNote}, comboText
		}
		return "ok", nil, comboText
	}
	// auxiliary points can confirm a partial match, never create one
	// from nothing and never mismatch alone.
	if cfg.Aux && aux >= 2 && (cov >= 0.5 || siteOK || perfOK) {
		return "ok", nil, weakRuleText("辅助信号")
	}
	if cfg.Aux && aux >= 1 && cov >= 0.5 && perf > 0 {
		return "ok", nil, weakRuleText("辅助信号")
	}
	return "unknown", nil, ""
}

var (
	nameDurHMSRe = regexp.MustCompile(`\b(\d{1,2}):(\d{2}):(\d{2})\b`)
	nameDurMinRe = regexp.MustCompile(`(?i)\b(\d{1,3})\s*(?:min|mins|minutes|分钟)\b`)
	videoExtRe   = regexp.MustCompile(`(?i)\.(mp4|mkv|avi|wmv|mov|ts|m4v|webm)(\s|$)`)
	imageExtRe   = regexp.MustCompile(`(?i)\.(jpg|jpeg|png|webp|gif|bmp)(\s|$)`)
)

// nameDurationSec extracts an explicit duration from a name
// (hh:mm:ss or NNmin/分钟); 0 when absent.
func nameDurationSec(s string) int {
	if m := nameDurHMSRe.FindStringSubmatch(s); m != nil {
		return atoi2(m[1])*3600 + atoi2(m[2])*60 + atoi2(m[3])
	}
	if m := nameDurMinRe.FindStringSubmatch(s); m != nil {
		return atoi2(m[1]) * 60
	}
	return 0
}

// containsIDToken: id occurs in hay not flanked by digits.
func containsIDToken(hay, id string) bool {
	for from := 0; ; {
		i := strings.Index(hay[from:], id)
		if i < 0 {
			return false
		}
		i += from
		beforeOK := i == 0 || hay[i-1] < '0' || hay[i-1] > '9'
		after := i + len(id)
		afterOK := after >= len(hay) || hay[after] < '0' || hay[after] > '9'
		if beforeOK && afterOK {
			return true
		}
		from = i + 1
	}
}

// fileStructure counts video/image files among preview names.
func fileStructure(names []string) (videos, images int) {
	for _, n := range names {
		if videoExtRe.MatchString(n) {
			videos++
		}
		if imageExtRe.MatchString(n) {
			images++
		}
	}
	return
}

// isMatchNote: labels carried on a matched row explaining a
// weak-but-accepted match — 日期早一天/日期晚一天 (date off
// by one), 月日写反 (month/day swapped), 缺日期/缺标题
// (site+cast-unique with fields missing), or a combination
// joined by 、. Such rows sort last among the matched,
// before mismatch.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func isMatchNote(x string) bool {
	for _, part := range strings.Split(x, "、") {
		switch part {
		case "日期早一天", "日期晚一天", "日期早两天", "日期晚两天", "月日写反", "缺日期", "缺标题", "演员名不全", "片商不一致", "片商不全", "片商+全部演员唯一":
		default:
			// 日期差N天 (date off by many days, title exact)
			if strings.HasPrefix(part, "日期差") && strings.HasSuffix(part, "天") &&
				allDigits(part[len("日期差"):len(part)-len("天")]) {
				continue
			}
			return false
		}
	}
	return x != ""
}

// applyMatchVerdict stores a verifyMatch verdict; a weak-match
// note on an ok verdict goes to DateNote, not MismatchReasons.
func applyMatchVerdict(r *Resource, st string, reasons []string) {
	r.MatchStatus = st
	r.MismatchReasons = nil
	r.DateNote = ""
	for _, x := range reasons {
		if st == "ok" && isMatchNote(x) {
			r.DateNote = x
		} else {
			r.MismatchReasons = append(r.MismatchReasons, x)
		}
	}
}

func verifyResource(sc Scene, codes []string, r *Resource) {
	if r.Imported || r.Uploaded {
		// Identity asserted by the import file / uploader on this
		// scene's page; the name alone must not re-mark it.
		r.MatchStatus, r.MismatchReasons = "ok", nil
		return
	}
	if r.MatchStatus == "ok" && isMatchNote(r.DateNote) &&
		(strings.Contains(r.DateNote, "缺日期") || strings.Contains(r.DateNote, "缺标题")) {
		// Site+cast-unique verdict: uniqueness was proven
		// against TPDB candidates when it matched; the name
		// alone (missing date/title) can never re-verify it,
		// so a local re-check must not flip it back to
		// mismatch and drop the label.
		r.MismatchReasons = nil
		return
	}
	st, rs := verifyMatch(sc, codes, []string{r.Name})
	applyMatchVerdict(r, st, rs)
	// Below-threshold search hits are listed, not filtered: mark
	// them mismatch with reasons unless a strong combination
	// verified them ok. Detail-page rows keep verifyMatch's verdict.
	if !r.Detail && r.MatchStatus != "ok" &&
		!keepResource(scoreResource(sc, codes, *r)) {
		// Merge signal-by-signal reasons, skipping categories
		// verifyMatch already named （日期不一致 vs 日期未对上）.
		for _, reason := range lowScoreMismatchReasons(sc, codes, *r) {
			cat := []rune(reason)
			dup := false
			for _, have := range r.MismatchReasons {
				if hr := []rune(have); len(cat) >= 2 && len(hr) >= 2 &&
					string(cat[:2]) == string(hr[:2]) {
					dup = true
				}
			}
			if !dup {
				r.MismatchReasons = append(r.MismatchReasons, reason)
			}
		}
		r.MatchStatus = "mismatch"
	}
}
