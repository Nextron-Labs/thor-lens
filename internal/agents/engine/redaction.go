package engine

import (
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	agentconfig "github.com/NextronSystems/thor-lens/internal/agents/config"
)

// Redaction replaces the identities in a model request with pseudonyms that
// stay the same for the whole run: the third user it meets is USER_3 in every
// field, path and command line, so the model can still correlate evidence.
// It masks precisely: a profile segment, a host, an account or a directory
// name, never a whole command line, so file names, arguments, hashes, rule
// names and URLs stay visible. What the model writes back is rehydrated before
// it is stored, so analysts read the real names.
//
//   - strip_hostnames: host and computer fields (also the eventlog Computer),
//     the event hostname, UNC hosts, account domains, and the host a THOR log
//     or audit trail is named after;
//   - strip_usernames: user, owner and account fields, DOMAIN\user and
//     user@domain, and the profile segment of a path (C:\Users\x, /home/x).
//     An account's domain and a computer account (NAME$) are masked as hosts
//     when either switch is on, since both name a computer or a domain.
//
// A host or user masked once is masked wherever it occurs in later text with
// no letter or digit touching it, also in existing annotations, which hold
// the real names that rehydration stored.
//   - strip_paths: each directory name in a path that is not a standard
//     system location, the file name kept;
//   - strip_ips: IPv4 addresses other than unspecified, loopback and
//     broadcast.
//
// Well-known principals (NT AUTHORITY\SYSTEM, BUILTIN\Users), profiles
// (Public, Default) and shares (C$, ADMIN$) are evidence, not identities, and
// stay.

const (
	pseudonymHost = "HOST"
	pseudonymUser = "USER"
	pseudonymDir  = "DIR"
	pseudonymIP   = "IP"
)

// placeholderPattern finds placeholder-shaped tokens. A masked identity can
// touch a word, as in HOST_2HOST_1 for two hosts with no separator between
// them, so it has no word boundaries; the digits run to the end, so USER_10
// is never read as USER_1.
var placeholderPattern = regexp.MustCompile(`(?:HOST|USER|DIR|IP)_[0-9]+`)

// pseudonyms maps the identities a run masked to their placeholders and back.
type pseudonyms struct {
	byIdentity map[string]string     // kind, NUL and the folded identity -> placeholder
	identities map[string]string     // placeholder -> identity as first masked
	issued     map[string]int        // kind -> placeholders issued
	known      map[string]*knownName // kind, NUL and the folded name -> name searched for in text
	knownOrder []*knownName          // the known names, the longest first; nil after a change
}

// knownName is a host or user name that text is searched for.
type knownName struct {
	key, kind, name, folded string
	pattern                 *regexp.Regexp // compiled on first use
}

func newPseudonyms() *pseudonyms {
	return &pseudonyms{
		byIdentity: make(map[string]string),
		identities: make(map[string]string),
		issued:     make(map[string]int),
		known:      make(map[string]*knownName),
	}
}

// placeholder returns the pseudonym of identity, issuing the next one of
// kind on first use. Identities differing only in case share one.
func (p *pseudonyms) placeholder(kind, identity string) string {
	key := kind + "\x00" + foldCase(identity)
	if placeholder, ok := p.byIdentity[key]; ok {
		return placeholder
	}
	p.issued[kind]++
	placeholder := fmt.Sprintf("%s_%d", kind, p.issued[kind])
	p.byIdentity[key] = placeholder
	p.identities[placeholder] = identity
	return placeholder
}

func (p *pseudonyms) isPlaceholder(value string) bool {
	_, ok := p.identities[value]
	return ok
}

// learn adds a host or user name to those searched for in every text.
func (p *pseudonyms) learn(kind, name string) {
	name = strings.TrimSpace(name)
	key := kind + "\x00" + foldCase(name)
	if _, known := p.known[key]; known || !searchableName(name) || p.isPlaceholder(name) {
		return
	}
	p.known[key] = &knownName{key: key, kind: kind, name: name, folded: foldCase(name)}
	p.knownOrder = nil
}

func (p *pseudonyms) knows(kind, name string) bool {
	_, known := p.known[kind+"\x00"+foldCase(name)]
	return known
}

// knownNames returns the known names, the longest first, so that a name never
// leaves a suffix of a longer one it is part of.
func (p *pseudonyms) knownNames() []*knownName {
	if p.knownOrder == nil {
		p.knownOrder = make([]*knownName, 0, len(p.known))
		for _, known := range p.known {
			p.knownOrder = append(p.knownOrder, known)
		}
		sort.Slice(p.knownOrder, func(i, j int) bool {
			left, right := p.knownOrder[i], p.knownOrder[j]
			if len(left.folded) != len(right.folded) {
				return len(left.folded) > len(right.folded)
			}
			return left.key < right.key
		})
	}
	return p.knownOrder
}

// rehydrate replaces each placeholder this run issued with its identity.
// Placeholder-shaped text the run never issued, such as one a model invented,
// stays as written.
func (p *pseudonyms) rehydrate(text string) string {
	t := &textRedaction{text: text}
	for _, loc := range p.placeholders(text) {
		t.replace(loc[0], loc[1], p.identities[text[loc[0]:loc[1]]])
	}
	return t.String()
}

// placeholders returns the spans of the placeholders this run issued in text.
func (p *pseudonyms) placeholders(text string) [][]int {
	if p == nil || len(p.identities) == 0 || !strings.Contains(text, "_") {
		return nil
	}
	var spans [][]int
	for _, loc := range placeholderPattern.FindAllStringIndex(text, -1) {
		if p.isPlaceholder(text[loc[0]:loc[1]]) {
			spans = append(spans, loc)
		}
	}
	return spans
}

// searchableName reports whether text is searched for a host or user name:
// one of two characters or more that starts and ends with a letter or digit,
// which keeps every placeholder in text apart from the letters and digits
// around it, and a drive letter from being taken for a host.
func searchableName(name string) bool {
	first, _ := utf8.DecodeRuneInString(name)
	last, _ := utf8.DecodeLastRuneInString(name)
	return isIdentityValue(name) && !wellKnownHosts[strings.ToLower(name)] && !wellKnownAccounts[strings.ToLower(name)] &&
		utf8.RuneCountInString(name) > 1 && isAlphanumeric(first) && isAlphanumeric(last)
}

// isIdentityValue rejects empty values and the "-" and "%%1793" fillers of
// Windows event records.
func isIdentityValue(value string) bool {
	return value != "" && value != "-" && !strings.HasPrefix(value, "%%")
}

func wordSet(words ...string) map[string]bool {
	set := make(map[string]bool, len(words))
	for _, word := range words {
		set[word] = true
	}
	return set
}

var (
	// wellKnownAccounts are built-in principals and profile folders.
	wellKnownAccounts = wordSet("system", "localsystem", "local service", "localservice", "network service",
		"networkservice", "administrator", "administrators", "guest", "defaultaccount", "wdagutilityaccount",
		"defaultuser0", "default", "default user", "public", "all users", "everyone", "creator owner",
		"creator group", "authenticated users", "users", "interactive", "service", "network", "batch",
		"anonymous logon", "trustedinstaller", "systemprofile", "root", "nobody", "daemon", "www-data", "shared")
	// wellKnownDomains are built-in authorities, the default workgroup, and
	// registry roots that read like DOMAIN\name.
	wellKnownDomains = wordSet(".", "nt authority", "authority", "builtin", "nt service", "service", "window manager",
		"font driver host", "iis apppool", "apppool", "nt virtual machine", "machine", "application package authority",
		"workgroup", "hklm", "hkcu", "hkcr", "hku", "hkcc", "system", "software", "sam", "security", "hardware")
	wellKnownHosts = wordSet("localhost", ".")
	// wellKnownDirs are standard system, profile and share directory names.
	wellKnownDirs = wordSet("windows", "system32", "syswow64", "sysnative", "winsxs", "drivers", "tasks", "spool",
		"temp", "tmp", "programdata", "program files", "program files (x86)", "common files", "users",
		"documents and settings", "public", "default", "appdata", "application data", "local settings", "local",
		"locallow", "roaming", "microsoft", "start menu", "programs", "startup", "desktop", "documents",
		"downloads", "inetpub", "wwwroot", "$recycle.bin", "prefetch", "home", "usr", "bin", "sbin", "lib",
		"lib64", "etc", "var", "opt", "log", "www", "html", "admin$", "ipc$", "print$", "sysvol", "netlogon")
)

func isWellKnownDir(name string) bool {
	name = strings.ToLower(name)
	// Administrative drive shares: C$, D$ and so on.
	return wellKnownDirs[name] || len(name) == 2 && name[1] == '$' && name[0] >= 'a' && name[0] <= 'z'
}

// fieldClass is what a structured field's key says its value is.
type fieldClass int

const (
	fieldText fieldClass = iota
	fieldHost
	fieldAccount
	fieldAccountDomain
	fieldPath
)

var hostFieldNames = wordSet("host", "computer", "computername", "workstation", "workstationname",
	"netbiosname", "machinename", "server", "servername")

var keySeparators = strings.NewReplacer("_", "", "-", "", " ", "")

func classifyField(key string) fieldClass {
	key = keySeparators.Replace(strings.ToLower(key))
	switch {
	case strings.Contains(key, "hostname") || hostFieldNames[key]:
		return fieldHost
	case strings.HasSuffix(key, "domain") || strings.HasSuffix(key, "domainname"):
		return fieldAccountDomain
	case strings.Contains(key, "username") || strings.HasSuffix(key, "user") || strings.HasSuffix(key, "owner") ||
		strings.HasSuffix(key, "accountname") || strings.HasSuffix(key, "principalname") ||
		key == "account" || key == "fullname" || key == "runas":
		return fieldAccount
	case strings.Contains(key, "path") || strings.Contains(key, "directory"):
		return fieldPath
	}
	return fieldText
}

// redactor masks values for one model request with the run's pseudonyms.
type redactor struct {
	cfg   agentconfig.RedactionConfig
	names *pseudonyms
}

// value redacts a decoded JSON value whose key has class. A field without a
// class of its own inherits its parent's, so that the parts of a user object
// stay masked as a user.
func (r *redactor) value(value interface{}, class fieldClass) interface{} {
	switch typed := value.(type) {
	case string:
		return r.field(typed, class)
	case []interface{}:
		result := make([]interface{}, len(typed))
		for index := range typed {
			result[index] = r.value(typed[index], class)
		}
		return result
	case map[string]interface{}:
		// Keys in order, so the run issues the same pseudonyms every time.
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		result := make(map[string]interface{}, len(typed))
		for _, key := range keys {
			child := classifyField(key)
			if child == fieldText {
				child = class
			}
			result[key] = r.value(typed[key], child)
		}
		return result
	default:
		return value
	}
}

func (r *redactor) field(value string, class fieldClass) string {
	identityParts := r.cfg.StripHostnames || r.cfg.StripUsernames
	switch {
	case class == fieldHost && r.cfg.StripHostnames:
		return r.host(value, true)
	case class == fieldAccount && identityParts:
		return r.account(value)
	case class == fieldAccountDomain && identityParts:
		return r.accountDomain(value)
	case class == fieldPath:
		return r.text(value, true)
	}
	return r.text(value, false)
}

// host returns the pseudonym of a whole host value, or of an account's
// domain. An IP address is masked as an IP when strip_ips is on. learn adds
// the host to those searched for in text.
func (r *redactor) host(value string, learn bool) string {
	host := strings.TrimSpace(value)
	if !isIdentityValue(host) || r.names.isPlaceholder(host) || wellKnownHosts[strings.ToLower(host)] {
		return value
	}
	if net.ParseIP(host) != nil && r.cfg.StripIPs {
		return r.names.placeholder(pseudonymIP, host)
	}
	if learn {
		r.names.learn(pseudonymHost, host)
	}
	return r.names.placeholder(pseudonymHost, host)
}

// account masks DOMAIN\user, user@domain or a bare user name.
func (r *redactor) account(value string) string {
	account := strings.TrimSpace(value)
	if !isIdentityValue(account) || r.names.isPlaceholder(account) || wellKnownAccounts[strings.ToLower(account)] {
		return value
	}
	if index := strings.LastIndexByte(account, '\\'); index >= 0 {
		if wellKnownDomains[strings.ToLower(account[:index])] {
			return value
		}
		return r.accountDomain(account[:index]) + `\` + r.user(account[index+1:])
	}
	if index := strings.LastIndexByte(account, '@'); index > 0 {
		return r.user(account[:index]) + "@" + r.accountDomain(account[index+1:])
	}
	return r.user(account)
}

func (r *redactor) user(name string) string {
	if !isIdentityValue(name) || r.names.isPlaceholder(name) || wellKnownAccounts[strings.ToLower(name)] {
		return name
	}
	if computer, ok := strings.CutSuffix(name, "$"); ok && computer != "" {
		// A computer account names its computer.
		return r.accountDomain(computer) + "$"
	}
	if !r.cfg.StripUsernames {
		return name
	}
	r.names.learn(pseudonymUser, name)
	return r.names.placeholder(pseudonymUser, name)
}

func (r *redactor) accountDomain(domain string) string {
	if wellKnownDomains[strings.ToLower(strings.TrimSpace(domain))] || !(r.cfg.StripHostnames || r.cfg.StripUsernames) {
		return domain
	}
	return r.host(domain, true)
}

var (
	emailPattern   = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9._%+-]*@[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	profilePattern = regexp.MustCompile(`(?i)(?:^|[\\/])(?:users|home|documents and settings)[\\/]`)
	drivePattern   = regexp.MustCompile(`[A-Za-z]:[\\/]`)
	uncPattern     = regexp.MustCompile(`\\\\[A-Za-z0-9][A-Za-z0-9._-]*`)
	ipv4Pattern    = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}\b`)
	// thorLogPattern finds the host in the name THOR gives its logs and audit
	// trails, HOST_thor_2026-08-06_0912.txt and HOST_audit_2026-08-06_0912.jsonl.
	thorLogPattern = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9-])([A-Za-z0-9][A-Za-z0-9-]*)_(?:thor|audit)_\d{4}-\d{2}-\d{2}_\d{4}`)
)

// segmentStop ends a path segment.
const segmentStop = ":*?\"'<>|;,\r\n\t"

// text redacts free text. Every replacement is a span of the original text,
// so nothing a replacement inserted is matched again. wholePath treats a
// value without a blank as one path even without a drive or root, as path
// fields hold registry-style and drive-less paths.
func (r *redactor) text(value string, wholePath bool) string {
	if value == "" {
		return value
	}
	t := &textRedaction{text: value}
	// Placeholders of an earlier pass are kept as they are.
	for _, loc := range r.names.placeholders(value) {
		t.replace(loc[0], loc[1], value[loc[0]:loc[1]])
	}
	var unc [][]int
	if strings.Contains(value, `\\`) {
		unc = uncHosts(value)
	}
	if r.cfg.StripHostnames {
		// A UNC host is a host everywhere in the text, also before its path,
		// and so is the host a THOR log is named after.
		for _, loc := range unc {
			if net.ParseIP(value[loc[0]:loc[1]]) == nil {
				r.names.learn(pseudonymHost, value[loc[0]:loc[1]])
			}
		}
		if strings.Contains(value, "_") {
			for _, match := range thorLogPattern.FindAllStringSubmatch(value, -1) {
				r.names.learn(pseudonymHost, match[1])
			}
		}
	}
	if r.cfg.StripHostnames || r.cfg.StripUsernames {
		r.knownNames(t)
	}
	if r.cfg.StripHostnames || r.cfg.StripUsernames {
		r.accounts(t)
	}
	if strings.ContainsAny(value, `\/`) {
		r.paths(t, unc, wholePath && !strings.ContainsAny(value, " \t"))
	}
	if r.cfg.StripIPs && strings.Contains(value, ".") {
		for _, loc := range ipv4Pattern.FindAllStringIndex(value, -1) {
			ip := net.ParseIP(value[loc[0]:loc[1]])
			if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.Equal(net.IPv4bcast) || !t.free(loc[0], loc[1]) {
				continue
			}
			t.replace(loc[0], loc[1], r.names.placeholder(pseudonymIP, value[loc[0]:loc[1]]))
		}
	}
	return t.String()
}

// knownNames masks each known host and user where no letter or digit touches
// it.
func (r *redactor) knownNames(t *textRedaction) {
	folded := ""
	for _, known := range r.names.knownNames() {
		if known.kind == pseudonymHost && !r.cfg.StripHostnames || known.kind == pseudonymUser && !r.cfg.StripUsernames {
			continue
		}
		if folded == "" {
			folded = foldCase(t.text)
		}
		if !strings.Contains(folded, known.folded) {
			continue
		}
		if known.pattern == nil {
			// regexp reads an invalid byte as U+FFFD, as foldCase does.
			known.pattern = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(string([]rune(known.name))))
		}
		for _, loc := range known.pattern.FindAllStringIndex(t.text, -1) {
			if !nameBounded(t.text, loc[0], loc[1]) || !t.free(loc[0], loc[1]) {
				continue
			}
			t.replace(loc[0], loc[1], r.names.placeholder(known.kind, t.text[loc[0]:loc[1]]))
		}
	}
}

// nameBounded reports whether the name text[start:end] is not part of a
// longer name: no letter or digit touches it. An underscore separates, so a
// host is found in a file name such as WS01_audit.jsonl.
func nameBounded(text string, start, end int) bool {
	before, _ := utf8.DecodeLastRuneInString(text[:start])
	after, _ := utf8.DecodeRuneInString(text[end:])
	return !isAlphanumeric(before) && !isAlphanumeric(after)
}

func isAlphanumeric(char rune) bool {
	return unicode.IsLetter(char) || unicode.IsDigit(char)
}

// isWordAt reports whether the rune that ends (before) or starts at index is
// a letter, digit or underscore.
func isWordAt(text string, index int, before bool) bool {
	var char rune
	switch {
	case before && index >= 0:
		char, _ = utf8.DecodeLastRuneInString(text[:index+1])
	case !before && index < len(text):
		char, _ = utf8.DecodeRuneInString(text[index:])
	default:
		return false
	}
	return char == '_' || unicode.IsLetter(char) || unicode.IsDigit(char)
}

// accounts masks DOMAIN\user standing alone (a NetBIOS-style upper-case
// domain, or a known host) and user@domain.
func (r *redactor) accounts(t *textRedaction) {
	text := t.text
	for slash := strings.IndexByte(text, '\\'); slash >= 0; slash = nextByte(text, '\\', slash+1) {
		start, end, ok := accountAt(text, slash)
		if !ok {
			continue
		}
		domain := text[start:slash]
		netBIOS := strings.ToUpper(domain) == domain && strings.ToLower(domain) != domain
		if wellKnownDomains[strings.ToLower(domain)] || !netBIOS && !r.names.knows(pseudonymHost, domain) {
			continue
		}
		t.mask(start, slash, r.accountDomain)
		t.mask(slash+1, end, r.user)
	}
	if !strings.Contains(text, "@") {
		return
	}
	for _, loc := range emailPattern.FindAllStringIndex(text, -1) {
		if loc[0] > 0 && (isWordAt(text, loc[0]-1, true) || strings.ContainsRune(".-%+", rune(text[loc[0]-1]))) ||
			isWordAt(text, loc[1], false) {
			continue
		}
		at := strings.IndexByte(text[loc[0]:loc[1]], '@') + loc[0]
		t.mask(loc[0], at, r.user)
		t.mask(at+1, loc[1], r.accountDomain)
	}
}

// accountAt returns the span of the DOMAIN\user whose backslash is at slash,
// when it stands alone: a domain of up to 15 letters, digits and hyphens
// after a blank, quote, '(', '=', ':', ',' or ';', and a user name that no
// path continues.
func accountAt(text string, slash int) (start, end int, ok bool) {
	start = slash
	for start > 0 && slash-start < 15 && isDomainByte(text[start-1]) {
		start--
	}
	if start == slash || !isAlphanumericByte(text[start]) ||
		start > 0 && !strings.ContainsRune(" \t\r\n\"'(=:,;", rune(text[start-1])) {
		return 0, 0, false
	}
	end = slash + 1
	if end == len(text) || !isAlphanumericByte(text[end]) {
		return 0, 0, false
	}
	for end < len(text) && (isDomainByte(text[end]) || strings.IndexByte("_.$", text[end]) >= 0) {
		end++
	}
	for text[end-1] == '.' {
		end--
	}
	if end < len(text) && (text[end] == '\\' || text[end] == '/') {
		return 0, 0, false
	}
	return start, end, true
}

func isDomainByte(char byte) bool {
	return isAlphanumericByte(char) || char == '-'
}

func isAlphanumericByte(char byte) bool {
	return 'a' <= char && char <= 'z' || 'A' <= char && char <= 'Z' || '0' <= char && char <= '9'
}

// paths masks the profile segment, the UNC host and, with strip_paths, the
// directory names of every path in the text.
func (r *redactor) paths(t *textRedaction, unc [][]int, whole bool) {
	text := t.text
	profileKind := pseudonymUser
	if !r.cfg.StripUsernames {
		profileKind = pseudonymDir
	}
	if r.cfg.StripUsernames || r.cfg.StripPaths {
		for _, loc := range profilePattern.FindAllStringIndex(text, -1) {
			end, separated := pathSegment(text, loc[1])
			if !separated {
				end = firstBlank(text, loc[1], end)
			}
			name := text[loc[1]:end]
			if isIdentityValue(name) && !wellKnownAccounts[strings.ToLower(name)] && !r.names.isPlaceholder(name) && t.free(loc[1], end) {
				if profileKind == pseudonymUser {
					r.names.learn(pseudonymUser, name)
				}
				t.replace(loc[1], end, r.names.placeholder(profileKind, name))
			}
		}
	}
	for _, loc := range unc {
		host := text[loc[0]:loc[1]]
		if net.ParseIP(host) == nil && r.cfg.StripHostnames && t.free(loc[0], loc[1]) {
			t.replace(loc[0], loc[1], r.host(host, true))
		}
		if loc[1] < len(text) && (text[loc[1]] == '\\' || text[loc[1]] == '/') {
			r.directories(t, loc[1]+1)
		}
	}
	if !r.cfg.StripPaths {
		return
	}
	rooted := len(unc) > 0
	for _, loc := range drivePattern.FindAllStringIndex(text, -1) {
		if isDriveAt(text, loc[0]) {
			rooted = true
			r.directories(t, loc[1])
		}
	}
	for index := strings.IndexByte(text, '/'); index >= 0; index = nextByte(text, '/', index+1) {
		if index+1 < len(text) && text[index+1] != '/' && text[index+1] != ' ' &&
			(index == 0 || strings.ContainsRune(" \t\r\n(\"'=,;", rune(text[index-1]))) {
			rooted = true
			r.directories(t, index+1)
		}
	}
	if whole && !rooted {
		r.directories(t, 0)
	}
}

// isDriveAt reports whether a drive letter starts at index: a letter that
// does not continue a word.
func isDriveAt(text string, index int) bool {
	return index >= 0 && text[index] < utf8.RuneSelf && unicode.IsLetter(rune(text[index])) && !isWordAt(text, index-1, true)
}

// uncHosts returns the spans of the hosts of the UNC paths in text.
func uncHosts(text string) [][]int {
	var hosts [][]int
	for _, loc := range uncPattern.FindAllStringIndex(text, -1) {
		// A UNC path starts a word, or follows a type prefix as in
		// File:\\host; doubled separators inside a path, as in C:\\x\\y, are
		// not one.
		if loc[0] > 0 && (!strings.ContainsRune(" \t\r\n\"'(=,;:", rune(text[loc[0]-1])) ||
			text[loc[0]-1] == ':' && isDriveAt(text, loc[0]-2)) ||
			loc[1] < len(text) && !strings.ContainsRune(`\/"' `, rune(text[loc[1]])) {
			continue
		}
		hosts = append(hosts, []int{loc[0] + 2, loc[1]})
	}
	return hosts
}

func nextByte(text string, char byte, from int) int {
	if index := strings.IndexByte(text[from:], char); index >= 0 {
		return from + index
	}
	return -1
}

// directories masks, with strip_paths, the directory names of the path whose
// first segment starts at start; the last segment is the file name and stays.
func (r *redactor) directories(t *textRedaction, start int) {
	if !r.cfg.StripPaths {
		return
	}
	text := t.text
	for start < len(text) {
		end, separated := pathSegment(text, start)
		if !separated {
			return
		}
		name := text[start:end]
		if name != "" && !isWellKnownDir(name) && !r.names.isPlaceholder(name) && t.free(start, end) {
			t.replace(start, end, r.names.placeholder(pseudonymDir, name))
		}
		start = end + 1
	}
}

// pathSegment returns where the path segment that starts at start ends, and
// whether a separator ends it. A blank continues a segment only between words
// without dots that do not start with '-' or '/', so that "Program Files" is
// one directory while "x.exe -arg" ends after its file name.
func pathSegment(text string, start int) (int, bool) {
	dotted := false
	for end := start; end < len(text); end++ {
		switch char := text[end]; {
		case char == '\\' || char == '/':
			return end, true
		case char == ' ':
			if dotted || !continuesSegment(text[end+1:]) {
				return end, false
			}
		case strings.IndexByte(segmentStop, char) >= 0:
			return end, false
		case char == '.':
			dotted = true
		}
	}
	return len(text), false
}

func continuesSegment(rest string) bool {
	word := rest
	if end := strings.IndexAny(rest, " \\/"+segmentStop); end >= 0 {
		word = rest[:end]
	}
	return word != "" && word[0] != '-' && !strings.Contains(word, ".")
}

func firstBlank(text string, start, end int) int {
	if blank := strings.IndexByte(text[start:end], ' '); blank >= 0 {
		return start + blank
	}
	return end
}

// textRedaction collects the replacements of one text. A span that overlaps
// an earlier replacement is not replaced, so earlier detectors win.
type textRedaction struct {
	text  string
	spans []redactedSpan
}

type redactedSpan struct {
	start, end  int
	replacement string
}

// free reports whether no earlier replacement overlaps the span. Callers
// check it before they issue a pseudonym, so none is issued for text that is
// not replaced.
func (t *textRedaction) free(start, end int) bool {
	if start >= end {
		return false
	}
	for _, span := range t.spans {
		if start < span.end && span.start < end {
			return false
		}
	}
	return true
}

// mask replaces a free span with what masked returns for it, when that
// differs: a part left as it is stays open to the later detectors.
func (t *textRedaction) mask(start, end int, masked func(string) string) {
	if t.free(start, end) {
		if replacement := masked(t.text[start:end]); replacement != t.text[start:end] {
			t.replace(start, end, replacement)
		}
	}
}

func (t *textRedaction) replace(start, end int, replacement string) {
	t.spans = append(t.spans, redactedSpan{start: start, end: end, replacement: replacement})
}

func (t *textRedaction) String() string {
	if len(t.spans) == 0 {
		return t.text
	}
	sort.Slice(t.spans, func(i, j int) bool { return t.spans[i].start < t.spans[j].start })
	var builder strings.Builder
	builder.Grow(len(t.text))
	position := 0
	for _, span := range t.spans {
		builder.WriteString(t.text[position:span.start])
		builder.WriteString(span.replacement)
		position = span.end
	}
	builder.WriteString(t.text[position:])
	return builder.String()
}
