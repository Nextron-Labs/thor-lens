package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/NextronSystems/thor-lens/internal/agents/llm"
	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
	"github.com/NextronSystems/thor-lens/internal/agents/scenario"
)

// maxCaseTags caps the existing tags shown to the model with every event.
const maxCaseTags = 50

// caseTagLister is the part of the MCP client that lists the case's tags.
type caseTagLister interface {
	ListTags(ctx context.Context, limit int) (*mcpclient.TagList, error)
}

// caseTagVocabulary is the case's most used tags, read once when the run starts.
type caseTagVocabulary struct {
	tags    []llm.CaseTag
	omitted int
}

// loadCaseTags reads the case's most used tags when a run starts, so that the
// model reuses them instead of writing new spellings of the same finding. A
// scenario that hides existing annotations from the model is not shown them,
// and a failed read is traced and leaves the run without them.
func (e *Engine) loadCaseTags(ctx context.Context) {
	lister, ok := e.mcpClient.(caseTagLister)
	if !ok || e.annotationContextMode() != scenario.AnnotationContextAll {
		return
	}
	list, err := lister.ListTags(ctx, maxCaseTags)
	if err != nil {
		e.thinkingLog.Add(PhasePlanning, "Existing case tags not read", err.Error())
		return
	}
	e.state.IncrementStat("mcp_calls")
	for _, tag := range list.Tags {
		if len(e.caseTags.tags) == maxCaseTags {
			break
		}
		e.caseTags.tags = append(e.caseTags.tags, llm.CaseTag{Tag: truncateAnnotationText(tag.Tag), Count: tag.Count})
	}
	e.caseTags.omitted = max(0, list.Total-len(e.caseTags.tags))
	e.thinkingLog.Add(PhasePlanning, "Read existing case tags",
		fmt.Sprintf("The model is shown the %d most used of %d tags to reuse.", len(e.caseTags.tags), len(e.caseTags.tags)+e.caseTags.omitted))
}

// attachCaseTags gives the investigation context a copy of the case's tags,
// which redaction may then change.
func (e *Engine) attachCaseTags(investigation *llm.InvestigationContext) {
	if investigation == nil || len(e.caseTags.tags) == 0 {
		return
	}
	investigation.CaseTags = slices.Clone(e.caseTags.tags)
	investigation.OmittedCaseTagCount = e.caseTags.omitted
}
