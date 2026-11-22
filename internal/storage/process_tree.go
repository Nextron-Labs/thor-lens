package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// ErrProcessTreePivotNotProcess is returned when the pivot of a process
	// tree is not a process event.
	ErrProcessTreePivotNotProcess = errors.New("pivot is not a process event")
	// ErrProcessTreePivotMissingPID is returned when object.pid of the pivot
	// is absent or not a non-negative integer.
	ErrProcessTreePivotMissingPID = errors.New("pivot process has no valid pid")
)

// maxProcessTreeRows bounds the process rows one tree reads. A scan logs a
// few hundred processes with up to four timeline rows each; a tree that
// reaches the bound is reported as truncated.
const maxProcessTreeRows = 40000

// The relation of a process to the pivot of its tree.
const (
	ProcessRelationPivot      = "pivot"
	ProcessRelationAncestor   = "ancestor"
	ProcessRelationChild      = "child"
	ProcessRelationDescendant = "descendant"
	ProcessRelationSibling    = "sibling"
	ProcessRelationOther      = "other"
)

// Where a node of a process tree comes from.
const (
	// ProcessSourceObject is a process THOR logged as its own object.
	ProcessSourceObject = "object"
	// ProcessSourceParentInfo is a parent that has no object of its own: its
	// PID, image and command line come from a child's parent_info.
	ProcessSourceParentInfo = "parent_info"
	// ProcessSourceTree is an earlier ancestor known only by the image path in
	// a descendant's tree field. It has no PID.
	ProcessSourceTree = "tree"
)

// ProcessTreeNode is one process of a tree. ID is the node's position in
// ProcessTree.Nodes plus one, so zero means "none" in ParentID. A selection
// of the nodes keeps these IDs.
type ProcessTreeNode struct {
	ID       int `json:"id"`
	ParentID int `json:"parent_id,omitempty"`
	Depth    int `json:"depth"`
	// Relation is the node's relation to the pivot.
	Relation string `json:"relation"`
	// Source says where the node comes from; only an "object" node has an
	// event.
	Source string `json:"source"`
	// PID is nil for a node known only by its image path.
	PID *int64 `json:"pid,omitempty"`
	// ParentPID is the PID THOR recorded as the parent, also when the tree
	// does not link to it: THOR's own ancestor chain disagrees when a parent
	// exited and its PID was given to another process.
	ParentPID int64  `json:"parent_pid,omitempty"`
	Name      string `json:"name,omitempty"`
	Image     string `json:"image,omitempty"`
	Command   string `json:"command,omitempty"`
	Owner     string `json:"owner,omitempty"`
	// Created is the process start time as THOR wrote it.
	Created string  `json:"created,omitempty"`
	Score   float64 `json:"score"`
	EventID string  `json:"event_id,omitempty"`
	// ParentInferred marks a node whose parent link does not rest on a PID:
	// the parent is the only logged process with the matching ancestor chain.
	ParentInferred bool `json:"parent_inferred,omitempty"`
	// ChildCount is the number of direct children in the tree.
	ChildCount int `json:"child_count"`
	// Session is the logon session THOR recorded, such as Console or Services.
	Session string `json:"session,omitempty"`
	// ListenPorts holds the ports the process listens on, each once, ascending.
	ListenPorts []int64 `json:"listen_ports,omitempty"`
	// RemoteConnections counts the connections that name a remote address.
	RemoteConnections int `json:"remote_connections,omitempty"`
	// HandleCount counts the handles THOR listed for the process.
	HandleCount int `json:"handle_count,omitempty"`
	// MemoryFindings counts what PE-Sieve reported for the process's memory:
	// implanted, replaced, patched or hooked modules and modified headers.
	MemoryFindings int `json:"memory_findings,omitempty"`
}

// ProcessTree is the process snapshot of the scan a pivot process belongs to.
// Nodes are in depth-first order: a parent before its children, siblings by
// start time and then PID.
type ProcessTree struct {
	Pivot       EventRow
	PivotNodeID int
	Nodes       []ProcessTreeNode
	// ProcessCount is the number of processes THOR logged as objects.
	ProcessCount int
	// Truncated reports that the scan has more process rows than one tree
	// reads, so processes may be missing.
	Truncated bool
	// ScanKey names the scan as ProcessScan.Key does.
	ScanKey string
}

// processScanKey names a scan among those of a case: host and scan ID, and
// the source file when one of the two is missing, as sameSourceScopeSQL tells
// scans apart.
func processScanKey(hostname, scanID, sourceFile string) string {
	hostname = strings.ToLower(strings.TrimSpace(hostname))
	scanID = strings.TrimSpace(scanID)
	if hostname != "" && scanID != "" {
		sourceFile = ""
	}
	return strings.Join([]string{hostname, scanID, sourceFile}, "|")
}

// flexibleInt64 reads a JSON number or a numeric string.
type flexibleInt64 struct {
	value int64
	valid bool
}

func (v *flexibleInt64) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(bytes.Trim(bytes.TrimSpace(data), `"`)))
	if text == "" || text == "null" {
		return nil
	}
	number, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		// A PID that is no integer leaves the field unset; the rest of the
		// object is still read.
		return nil
	}
	v.value, v.valid = number, true
	return nil
}

type processTreeObject struct {
	PID        flexibleInt64 `json:"pid"`
	Name       string        `json:"name"`
	Command    string        `json:"command"`
	Owner      string        `json:"owner"`
	Created    string        `json:"created"`
	Image      processImage  `json:"image"`
	ParentInfo struct {
		PID     flexibleInt64 `json:"pid"`
		Exe     string        `json:"exe"`
		Command string        `json:"command"`
	} `json:"parent_info"`
	// Tree holds the image paths of the ancestors and of the process itself,
	// the oldest ancestor first. An ancestor without a readable image is
	// written as "(PID n)".
	Tree        []string                  `json:"tree"`
	Session     string                    `json:"session"`
	ListenPorts []flexibleInt64           `json:"listen_ports"`
	Connections []processConnectionObject `json:"connections"`
	Handles     []processHandleObject     `json:"handles"`
	PeSieve     *processPeSieveObject     `json:"pe_sieve"`
	Threads     []json.RawMessage         `json:"threads"`
	Sections    []processSectionObject    `json:"sections"`
}

type processConnectionObject struct {
	Status     string        `json:"status"`
	IP         string        `json:"ip"`
	Port       flexibleInt64 `json:"port"`
	RemoteIP   string        `json:"remote_ip"`
	RemotePort flexibleInt64 `json:"remote_port"`
	Protocol   string        `json:"protocol"`
}

type processHandleObject struct {
	Name   string          `json:"name"`
	Handle json.RawMessage `json:"handle"`
	Type   string          `json:"handle_type"`
}

type processPeSieveObject struct {
	SuspiciousSections int `json:"suspicious_sections"`
	Replaced           int `json:"replaced"`
	HeaderModified     int `json:"hdr_mod"`
	UnreachableFile    int `json:"unreachable_file"`
	Patched            int `json:"patched"`
	IATHooked          int `json:"iat_hooked"`
	Implanted          int `json:"implanted"`
	Other              int `json:"other"`
	Skipped            int `json:"skipped"`
	Errors             int `json:"errors"`
}

// findings is the number of modifications PE-Sieve reported. A report that
// only counts suspicious sections gives that count.
func (p *processPeSieveObject) findings() int {
	if p == nil {
		return 0
	}
	if total := p.Replaced + p.HeaderModified + p.Patched + p.IATHooked + p.Implanted + p.Other; total > 0 {
		return total
	}
	return p.SuspiciousSections
}

type processSectionObject struct {
	Name        string          `json:"name"`
	Address     uint64          `json:"address"`
	Size        uint64          `json:"size"`
	SparseData  json.RawMessage `json:"sparse_data"`
	Permissions struct {
		Readable   bool `json:"readable"`
		Writable   bool `json:"writable"`
		Executable bool `json:"executable"`
	} `json:"permissions"`
}

// processImage reads the image of a process: THOR 11 writes a file object
// with a path, and a plain path is accepted too.
type processImage struct {
	Path   string
	Hashes struct {
		MD5    string `json:"md5"`
		SHA1   string `json:"sha1"`
		SHA256 string `json:"sha256"`
	}
	// PEInfo is nil when THOR did not read the image as a PE file.
	PEInfo *processImagePEInfo
}

type processImagePEInfo struct {
	Company     string `json:"company"`
	Description string `json:"description"`
	Signed      *bool  `json:"signed"`
	Signatures  []struct {
		CertificateName string `json:"certificate_name"`
	} `json:"signatures"`
}

func (i *processImage) UnmarshalJSON(data []byte) error {
	var path string
	if json.Unmarshal(data, &path) == nil {
		i.Path = path
		return nil
	}
	// Each part is read on its own, so that one of an unexpected type leaves
	// the others.
	var object struct {
		Path   json.RawMessage `json:"path"`
		Hashes json.RawMessage `json:"hashes"`
		PEInfo json.RawMessage `json:"pe_info"`
	}
	if json.Unmarshal(data, &object) != nil {
		return nil
	}
	_ = json.Unmarshal(object.Path, &i.Path)
	_ = json.Unmarshal(object.Hashes, &i.Hashes)
	if len(object.PEInfo) > 0 && string(object.PEInfo) != "null" {
		var info processImagePEInfo
		var wrongType *json.UnmarshalTypeError
		if err := json.Unmarshal(object.PEInfo, &info); err == nil || errors.As(err, &wrongType) {
			i.PEInfo = &info
		}
	}
	return nil
}

// processTreeRecord is one timeline row of a logged process.
type processTreeRecord struct {
	object   processTreeObject
	objectID string
	eventID  string
	timeKind string
	score    float64
	isPivot  bool
}

// sameSourceScopeSQL keeps the rows of a pivot's source scope. The query must
// provide source_hostname, source_scan_id and source_provenance, and the
// arguments hold the pivot's lower-cased host name, scan ID and source file.
// A complete matching identity can span imported files; incomplete identities
// require matching provenance without contradicting any known identity.
// Legacy rows with no provenance retain only their exact partial identity.
func sameSourceScopeSQL(hostnameArg, scanIDArg, sourceFileArg int) string {
	return fmt.Sprintf(`
		  AND (source_hostname = '' OR $%[1]d = '' OR source_hostname = $%[1]d)
		  AND (source_scan_id = '' OR $%[2]d = '' OR source_scan_id = $%[2]d)
		  AND (
		      ($%[1]d <> '' AND $%[2]d <> '' AND source_hostname = $%[1]d AND source_scan_id = $%[2]d)
		      OR ($%[3]d <> '' AND source_provenance = $%[3]d)
		      OR ($%[3]d = '' AND source_provenance = '' AND source_hostname = $%[1]d AND source_scan_id = $%[2]d)
		  )`, hostnameArg, scanIDArg, sourceFileArg)
}

// GetProcessTreeContext returns the process tree of the scan the process
// event eventID belongs to. THOR logs the processes that ran when it scanned,
// so the tree is that snapshot and not a history of process starts.
//
// Host and scan identify the scan when both are available; imported source
// provenance supplies the fallback for audit trails, as it does for a
// log-line neighborhood. The saved exclusion filters and the configured date
// window do not apply: the tree reconstructs the scan's process list.
func (e *DuckDBEngine) GetProcessTreeContext(ctx context.Context, eventID string) (*ProcessTree, error) {
	pivot, err := e.GetEventDetailContext(ctx, eventID)
	if err != nil {
		return nil, err
	}
	if !isProcessObjectType(pivot.ObjectType) {
		return nil, ErrProcessTreePivotNotProcess
	}
	pivotObject, ok := parseProcessTreeObject(pivot.RawObject)
	if !ok || !pivotObject.PID.valid || pivotObject.PID.value < 0 {
		return nil, ErrProcessTreePivotMissingPID
	}

	query := `
		WITH processes AS (
			SELECT event_id, object_id, time_kind, score,
			       COALESCE(raw_object, '') AS raw_object,
			       ` + scanIdentityHostnameSQL + ` AS source_hostname,
			       ` + scanIdentityScanIDSQL + ` AS source_scan_id,
			       COALESCE(source_file, '') AS source_provenance
			FROM events
			WHERE LOWER(TRIM(object_type)) = 'process'
		)
		SELECT event_id, object_id, time_kind, score, raw_object
		FROM processes
		WHERE event_id <> $4` + sameSourceScopeSQL(1, 2, 3) + `
		ORDER BY event_id
		LIMIT ` + strconv.Itoa(maxProcessTreeRows+1)
	rows, err := e.db.QueryContext(ctx, query,
		strings.ToLower(strings.TrimSpace(pivot.Hostname)),
		strings.TrimSpace(pivot.ScanID),
		pivot.SourceFile,
		eventID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	records := []processTreeRecord{{
		object:   pivotObject,
		objectID: pivot.ObjectID,
		eventID:  pivot.EventID,
		timeKind: pivot.TimeKind,
		score:    pivot.Score,
		isPivot:  true,
	}}
	truncated := false
	for rows.Next() {
		if len(records) > maxProcessTreeRows {
			truncated = true
			break
		}
		var record processTreeRecord
		var rawObject string
		if err := rows.Scan(&record.eventID, &record.objectID, &record.timeKind, &record.score, &rawObject); err != nil {
			return nil, err
		}
		object, ok := parseProcessTreeObject(rawObject)
		if !ok || !object.PID.valid || object.PID.value < 0 {
			continue
		}
		record.object = object
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	tree := buildProcessTree(records)
	tree.Pivot = *pivot
	tree.Truncated = truncated
	tree.ScanKey = processScanKey(pivot.Hostname, pivot.ScanID, pivot.SourceFile)
	return tree, nil
}

func isProcessObjectType(objectType string) bool {
	return strings.EqualFold(strings.TrimSpace(objectType), "process")
}

// parseProcessTreeObject reads the fields of a process object that place it in
// a tree. It reports false for text that is no JSON object.
func parseProcessTreeObject(raw string) (processTreeObject, bool) {
	var object processTreeObject
	if strings.TrimSpace(raw) == "" {
		return object, false
	}
	if err := json.Unmarshal([]byte(raw), &object); err != nil {
		// A field of another type than expected, such as a name written as a
		// number, leaves that field empty; the other fields are still read.
		var wrongType *json.UnmarshalTypeError
		if !errors.As(err, &wrongType) {
			return processTreeObject{}, false
		}
	}
	return object, true
}

// processTreeDraft is a node while the tree is linked.
type processTreeDraft struct {
	node ProcessTreeNode
	// object is the logged process; a node without an object of its own has
	// the zero value.
	object processTreeObject
	// chain is the node's ancestor chain as THOR's tree field gives it: the
	// image paths from the oldest ancestor to the node itself.
	chain     []string
	createdAt time.Time
	parent    *processTreeDraft
	children  []*processTreeDraft
}

// processTreeBuilder links the logged processes of one scan.
type processTreeBuilder struct {
	nodes []*processTreeDraft
	// byPID holds the logged processes and the parents known from a child's
	// parent_info.
	byPID map[int64]*processTreeDraft
	// loggedByChain holds the logged processes by their ancestor chain, and
	// pathNodes the ancestors known only by such a chain.
	loggedByChain map[string][]*processTreeDraft
	pathNodes     map[string]*processTreeDraft
	pivot         *processTreeDraft
}

// buildProcessTree links records, one or more per process, into a tree. One
// record is the pivot.
func buildProcessTree(records []processTreeRecord) *ProcessTree {
	builder := &processTreeBuilder{
		byPID:         make(map[int64]*processTreeDraft),
		loggedByChain: make(map[string][]*processTreeDraft),
		pathNodes:     make(map[string]*processTreeDraft),
	}
	logged := builder.addLoggedProcesses(records)
	for _, draft := range logged {
		builder.linkToParent(draft)
	}
	builder.breakCycles()

	roots := make([]*processTreeDraft, 0)
	for _, draft := range builder.nodes {
		if draft.parent == nil {
			roots = append(roots, draft)
		}
	}
	sortProcessDrafts(roots)

	ordered := make([]*processTreeDraft, 0, len(builder.nodes))
	var walk func(draft *processTreeDraft, parentID, depth int)
	walk = func(draft *processTreeDraft, parentID, depth int) {
		draft.node.ID = len(ordered) + 1
		draft.node.ParentID = parentID
		draft.node.Depth = depth
		draft.node.ChildCount = len(draft.children)
		ordered = append(ordered, draft)
		sortProcessDrafts(draft.children)
		for _, child := range draft.children {
			walk(child, draft.node.ID, depth+1)
		}
	}
	for _, root := range roots {
		walk(root, 0, 0)
	}

	tree := &ProcessTree{
		ProcessCount: len(logged),
		Nodes:        make([]ProcessTreeNode, 0, len(ordered)),
	}
	relations := processRelations(builder.pivot)
	for _, draft := range ordered {
		draft.node.Relation = ProcessRelationOther
		if relation, ok := relations[draft]; ok {
			draft.node.Relation = relation
		}
		tree.Nodes = append(tree.Nodes, draft.node)
	}
	if builder.pivot != nil {
		tree.PivotNodeID = builder.pivot.node.ID
	}
	return tree
}

// addLoggedProcesses makes one node per PID. A process has a row per
// timestamp: the pivot row represents the pivot, and the row of its start
// time any other process.
func (b *processTreeBuilder) addLoggedProcesses(records []processTreeRecord) []*processTreeDraft {
	chosen := make(map[int64]processTreeRecord, len(records))
	for _, record := range records {
		pid := record.object.PID.value
		if current, seen := chosen[pid]; !seen || betterProcessRecord(record, current) {
			chosen[pid] = record
		}
	}
	pids := make([]int64, 0, len(chosen))
	for pid := range chosen {
		pids = append(pids, pid)
	}
	sort.Slice(pids, func(i, j int) bool { return pids[i] < pids[j] })

	logged := make([]*processTreeDraft, 0, len(pids))
	for _, pid := range pids {
		record := chosen[pid]
		object := record.object
		nodePID := pid
		draft := &processTreeDraft{
			node: ProcessTreeNode{
				Source:  ProcessSourceObject,
				PID:     &nodePID,
				Name:    processDisplayName(object.Name, object.Image.Path),
				Image:   object.Image.Path,
				Command: object.Command,
				Owner:   object.Owner,
				Created: object.Created,
				Score:   record.score,
				EventID: record.eventID,

				Session:           strings.TrimSpace(object.Session),
				ListenPorts:       processListenPorts(object),
				RemoteConnections: processRemoteConnections(object),
				HandleCount:       len(object.Handles),
				MemoryFindings:    object.PeSieve.findings(),
			},
			object:    object,
			chain:     object.Tree,
			createdAt: parseProcessCreated(object.Created),
		}
		if parentPID := object.ParentInfo.PID; parentPID.valid && parentPID.value > 0 {
			draft.node.ParentPID = parentPID.value
		}
		b.nodes = append(b.nodes, draft)
		b.byPID[pid] = draft
		if len(object.Tree) > 0 {
			key := processChainKey(object.Tree)
			b.loggedByChain[key] = append(b.loggedByChain[key], draft)
		}
		if record.isPivot {
			b.pivot = draft
		}
		logged = append(logged, draft)
	}
	return logged
}

// betterProcessRecord reports whether candidate represents a process better
// than current.
func betterProcessRecord(candidate, current processTreeRecord) bool {
	if candidate.isPivot != current.isPivot {
		return candidate.isPivot
	}
	candidateCreated := strings.EqualFold(candidate.timeKind, "CREATED")
	currentCreated := strings.EqualFold(current.timeKind, "CREATED")
	if candidateCreated != currentCreated {
		return candidateCreated
	}
	return candidate.eventID < current.eventID
}

// linkToParent gives a logged process its parent.
//
// The parent PID alone is not enough: Windows keeps the PID of a parent that
// exited and may give it to an unrelated process. THOR resolves that when it
// writes the tree field, so a logged process with the parent PID is the
// parent only when its own chain is the child's chain without the child.
func (b *processTreeBuilder) linkToParent(draft *processTreeDraft) {
	chain := draft.chain
	parentPID := draft.node.ParentPID
	if parentPID == 0 || parentPID == *draft.node.PID {
		return
	}
	if parent, logged := b.byPID[parentPID]; logged && parent.node.Source == ProcessSourceObject {
		if len(chain) == 0 || len(parent.chain) == 0 || processChainKey(parent.chain) == processChainKey(chain[:len(chain)-1]) {
			attachProcess(parent, draft)
			return
		}
		// The PID now belongs to another process. What the chain says about
		// the real parent, which no longer runs, is all there is.
		if len(chain) >= 2 {
			attachProcess(b.pathNode(chain[:len(chain)-1]), draft)
		}
		return
	}
	attachProcess(b.parentInfoNode(parentPID, draft), draft)
}

// parentInfoNode returns the node of a parent that THOR did not log as an
// object, made from the parent_info of child. Children of one parent share
// it.
func (b *processTreeBuilder) parentInfoNode(pid int64, child *processTreeDraft) *processTreeDraft {
	if existing, ok := b.byPID[pid]; ok {
		return existing
	}
	info := child.object.ParentInfo
	image := info.Exe
	var chain []string
	if len(child.chain) >= 2 {
		chain = child.chain[:len(child.chain)-1]
		if image == "" && !isProcessChainPID(chain[len(chain)-1]) {
			image = chain[len(chain)-1]
		}
	}
	nodePID := pid
	node := &processTreeDraft{
		node: ProcessTreeNode{
			Source:  ProcessSourceParentInfo,
			PID:     &nodePID,
			Name:    processDisplayName("", image),
			Image:   image,
			Command: info.Command,
		},
		chain: chain,
	}
	b.nodes = append(b.nodes, node)
	b.byPID[pid] = node
	if len(chain) >= 2 {
		b.attachUnderChain(node, chain[:len(chain)-1])
	}
	return node
}

// attachUnderChain gives node the parent whose ancestor chain is chain. The
// only logged process with that chain is taken to be the parent; without
// exactly one, the parent is a node known by its image path alone.
func (b *processTreeBuilder) attachUnderChain(node *processTreeDraft, chain []string) {
	if candidates := b.loggedByChain[processChainKey(chain)]; len(candidates) == 1 && candidates[0] != node {
		attachProcess(candidates[0], node)
		node.node.ParentInferred = true
		return
	}
	attachProcess(b.pathNode(chain), node)
}

// pathNode returns the node of an ancestor that is known only as the last
// entry of chain. Descendants with the same chain share it.
func (b *processTreeBuilder) pathNode(chain []string) *processTreeDraft {
	key := processChainKey(chain)
	if existing, ok := b.pathNodes[key]; ok {
		return existing
	}
	entry := chain[len(chain)-1]
	node := &processTreeDraft{
		node:  ProcessTreeNode{Source: ProcessSourceTree},
		chain: chain,
	}
	if pid, ok := parseProcessChainPID(entry); ok {
		// THOR writes "(PID n)" for an ancestor whose image it could not read.
		if existing, known := b.byPID[pid]; known {
			b.pathNodes[key] = existing
			return existing
		}
		node.node.PID = &pid
		b.byPID[pid] = node
	} else {
		node.node.Image = entry
		node.node.Name = processDisplayName("", entry)
	}
	b.nodes = append(b.nodes, node)
	b.pathNodes[key] = node
	if len(chain) >= 2 {
		b.attachUnderChain(node, chain[:len(chain)-1])
	}
	return node
}

func attachProcess(parent, child *processTreeDraft) {
	if parent == nil || parent == child || child.parent != nil {
		return
	}
	child.parent = parent
	parent.children = append(parent.children, child)
}

// breakCycles makes a root of a process whose parent links lead back to
// itself, which contradictory parent PIDs without a tree field can produce.
func (b *processTreeBuilder) breakCycles() {
	for _, start := range b.nodes {
		seen := map[*processTreeDraft]bool{start: true}
		for current := start; current.parent != nil; current = current.parent {
			if !seen[current.parent] {
				seen[current.parent] = true
				continue
			}
			parent := current.parent
			current.parent = nil
			for index, child := range parent.children {
				if child == current {
					parent.children = append(parent.children[:index:index], parent.children[index+1:]...)
					break
				}
			}
			break
		}
	}
}

// processRelations returns the relation of every node related to the pivot.
func processRelations(pivot *processTreeDraft) map[*processTreeDraft]string {
	relations := make(map[*processTreeDraft]string)
	if pivot == nil {
		return relations
	}
	relations[pivot] = ProcessRelationPivot
	for ancestor := pivot.parent; ancestor != nil; ancestor = ancestor.parent {
		relations[ancestor] = ProcessRelationAncestor
	}
	if pivot.parent != nil {
		for _, sibling := range pivot.parent.children {
			if sibling != pivot {
				relations[sibling] = ProcessRelationSibling
			}
		}
	}
	var descend func(parent *processTreeDraft, relation string)
	descend = func(parent *processTreeDraft, relation string) {
		for _, child := range parent.children {
			relations[child] = relation
			descend(child, ProcessRelationDescendant)
		}
	}
	descend(pivot, ProcessRelationChild)
	return relations
}

// sortProcessDrafts orders siblings by start time and then PID. A node
// without a start time, an ancestor that no longer runs, comes first.
func sortProcessDrafts(drafts []*processTreeDraft) {
	sort.SliceStable(drafts, func(i, j int) bool {
		left, right := drafts[i], drafts[j]
		if !left.createdAt.Equal(right.createdAt) {
			return left.createdAt.Before(right.createdAt)
		}
		leftPID, rightPID := int64(-1), int64(-1)
		if left.node.PID != nil {
			leftPID = *left.node.PID
		}
		if right.node.PID != nil {
			rightPID = *right.node.PID
		}
		if leftPID != rightPID {
			return leftPID < rightPID
		}
		return strings.ToLower(left.node.Image) < strings.ToLower(right.node.Image)
	})
}

// processChainKey compares ancestor chains as Windows compares paths.
func processChainKey(chain []string) string {
	return strings.ToLower(strings.Join(chain, "\x00"))
}

func isProcessChainPID(entry string) bool {
	_, ok := parseProcessChainPID(entry)
	return ok
}

// parseProcessChainPID reads the "(PID n)" entry of a tree field.
func parseProcessChainPID(entry string) (int64, bool) {
	text := strings.TrimSpace(entry)
	if !strings.HasPrefix(text, "(PID ") || !strings.HasSuffix(text, ")") {
		return 0, false
	}
	pid, err := strconv.ParseInt(strings.TrimSpace(text[len("(PID "):len(text)-1]), 10, 64)
	if err != nil || pid < 0 {
		return 0, false
	}
	return pid, true
}

// processDisplayName is the process name, or the file name of its image.
func processDisplayName(name, image string) string {
	if name = strings.TrimSpace(name); name != "" {
		return name
	}
	image = strings.TrimSpace(image)
	if index := strings.LastIndexAny(image, `\/`); index >= 0 {
		return image[index+1:]
	}
	return image
}

// processListenPorts returns the ports a process listens on, each once and
// ascending: THOR's listen_ports and the local port of every connection in
// the LISTEN state.
func processListenPorts(object processTreeObject) []int64 {
	seen := make(map[int64]bool)
	for _, port := range object.ListenPorts {
		if port.valid && port.value > 0 {
			seen[port.value] = true
		}
	}
	for _, connection := range object.Connections {
		if isListeningConnection(connection) && connection.Port.valid && connection.Port.value > 0 {
			seen[connection.Port.value] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	ports := make([]int64, 0, len(seen))
	for port := range seen {
		ports = append(ports, port)
	}
	sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
	return ports
}

func isListeningConnection(connection processConnectionObject) bool {
	return strings.EqualFold(strings.TrimSpace(connection.Status), "LISTEN")
}

// hasRemoteAddress reports that a connection names a peer. THOR writes the
// wildcard address for a listening socket on some systems.
func hasRemoteAddress(connection processConnectionObject) bool {
	switch strings.TrimSpace(connection.RemoteIP) {
	case "", "0.0.0.0", "::", "*":
		return false
	}
	return !isListeningConnection(connection)
}

func processRemoteConnections(object processTreeObject) int {
	count := 0
	for _, connection := range object.Connections {
		if hasRemoteAddress(connection) {
			count++
		}
	}
	return count
}

func parseProcessCreated(created string) time.Time {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(created))
	if err != nil {
		return time.Time{}
	}
	return parsed.UTC()
}

// processRelationRank orders the relations by how much they say about the
// pivot.
var processRelationRank = map[string]int{
	ProcessRelationPivot:      0,
	ProcessRelationAncestor:   1,
	ProcessRelationChild:      2,
	ProcessRelationDescendant: 3,
	ProcessRelationSibling:    4,
	ProcessRelationOther:      5,
}

// Select returns at most limit nodes of the tree in tree order, and the
// number of nodes the selection has without the limit. The lineage is the
// pivot with its ancestors, descendants and siblings; all selects every
// process of the scan. Under a limit the pivot and its ancestors stay, then
// children, further descendants, siblings and the other processes, so every
// selected node but a root has its parent in the selection.
func (t *ProcessTree) Select(all bool, limit int) ([]ProcessTreeNode, int) {
	selected := make([]ProcessTreeNode, 0, len(t.Nodes))
	for _, node := range t.Nodes {
		if all || node.Relation != ProcessRelationOther {
			selected = append(selected, node)
		}
	}
	total := len(selected)
	if limit <= 0 || total <= limit {
		return selected, total
	}
	sort.SliceStable(selected, func(i, j int) bool {
		return processRelationRank[selected[i].Relation] < processRelationRank[selected[j].Relation]
	})
	selected = selected[:limit]
	sort.Slice(selected, func(i, j int) bool { return selected[i].ID < selected[j].ID })
	return selected, total
}
