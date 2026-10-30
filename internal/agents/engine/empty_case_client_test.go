package engine

import (
	"context"

	"github.com/NextronSystems/thor-lens/internal/agents/mcpclient"
)

// emptyCaseClient answers every forensicClient call as the MCP endpoint of a
// case without events does: it finds nothing, writes every annotation and
// fails nothing. Its search pages come from one unchanging case snapshot.
// Test doubles embed it and script only the calls their tests depend on.
type emptyCaseClient struct{}

func (emptyCaseClient) SearchEvents(context.Context, mcpclient.SearchParams) ([]mcpclient.Event, error) {
	return nil, nil
}

func (emptyCaseClient) SearchEventsPage(_ context.Context, params mcpclient.SearchParams) (*mcpclient.SearchEventsPage, error) {
	return &mcpclient.SearchEventsPage{NextOffset: params.Offset, DataVersion: 1, ExclusionVersion: "filters-1"}, nil
}

func (emptyCaseClient) GetHighScoreEvents(context.Context, int, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (emptyCaseClient) GetHighScoreEventsUpTo(context.Context, int, int, int) (*mcpclient.HighScoreEventsResult, error) {
	return &mcpclient.HighScoreEventsResult{Pages: 1}, nil
}

func (emptyCaseClient) GetEvent(context.Context, string) (*mcpclient.Event, error) {
	return nil, nil
}

func (emptyCaseClient) GetEventsAroundTime(context.Context, string, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (emptyCaseClient) GetEventsAroundTimeWithLimit(context.Context, string, int, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (emptyCaseClient) GetEventsAroundTimeResult(context.Context, string, int, int) (*mcpclient.EventsAroundTimeResult, error) {
	return &mcpclient.EventsAroundTimeResult{}, nil
}

func (emptyCaseClient) FindRelatedEvents(context.Context, string, string, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (emptyCaseClient) FindRelatedEventsWithWindow(context.Context, string, int, int) ([]mcpclient.Event, error) {
	return nil, nil
}

func (emptyCaseClient) FindRelatedEventsResult(context.Context, string, int, int, int) (*mcpclient.RelatedEventsResult, error) {
	return &mcpclient.RelatedEventsResult{}, nil
}

func (emptyCaseClient) GetLogLineNeighborhood(context.Context, string, int, int) (*mcpclient.LogLineNeighborhoodResult, error) {
	return &mcpclient.LogLineNeighborhoodResult{}, nil
}

func (emptyCaseClient) GetCaseInfo(context.Context) (*mcpclient.CaseInfo, error) {
	return &mcpclient.CaseInfo{}, nil
}

func (emptyCaseClient) AddTag(context.Context, string, string, string) error { return nil }
func (emptyCaseClient) AddComment(context.Context, string, string) error     { return nil }
func (emptyCaseClient) SetBookmark(context.Context, string, bool) error      { return nil }

func (emptyCaseClient) SetAnnotationProvenance(mcpclient.AnnotationProvenance) {}

func (emptyCaseClient) ApplyAgentAnnotationBundle(
	context.Context, string, []string, string, bool, string, mcpclient.AnnotationProvenance,
) error {
	return nil
}
