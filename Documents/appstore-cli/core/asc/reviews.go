package asc

import (
	"fmt"
	"net/url"

	"github.com/dallaslabs/appctl/core/store"
)

// ReviewQuery narrows ListReviewDetails (server side where Apple supports it).
type ReviewQuery struct {
	Rating    int    // 1..5, 0 = any
	Territory string // ISO alpha-3, e.g. USA
	Limit     int    // 0 = 200
}

// ListReviewDetails lists customer reviews newest first, each with its
// developer response (if any) resolved from the included resources.
func (c *Client) ListReviewDetails(appID string, qy ReviewQuery) ([]store.Review, error) {
	q := url.Values{}
	q.Set("include", "response")
	q.Set("sort", "-createdDate")
	limit := qy.Limit
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	q.Set("limit", fmt.Sprint(limit))
	if qy.Rating > 0 {
		q.Set("filter[rating]", fmt.Sprint(qy.Rating))
	}
	if qy.Territory != "" {
		q.Set("filter[territory]", qy.Territory)
	}
	var payload map[string]any
	if err := c.getJSON(fmt.Sprintf("/v1/apps/%s/customerReviews", url.PathEscape(appID)), q, &payload); err != nil {
		return nil, err
	}
	responses := map[string]map[string]any{}
	if included, ok := payload["included"].([]any); ok {
		for _, raw := range included {
			if m, ok := raw.(map[string]any); ok && str(m, "type") == "customerReviewResponses" {
				responses[str(m, "id")] = attrs(m)
			}
		}
	}
	out := make([]store.Review, 0, len(dataItems(payload)))
	for _, item := range dataItems(payload) {
		a := attrs(item)
		r := store.Review{
			ID:           str(item, "id"),
			Store:        "ios",
			Rating:       intVal(a, "rating"),
			Title:        firstNonEmpty(str(a, "title"), str(a, "headline")),
			Body:         firstNonEmpty(str(a, "body"), str(a, "review")),
			ReviewerName: firstNonEmpty(str(a, "reviewerNickname"), str(a, "reviewerName"), str(a, "nickname")),
			Date:         firstNonEmpty(str(a, "createdDate"), str(a, "lastModifiedDate")),
			AppVersion:   str(a, "appVersionString"),
			Territory:    str(a, "territory"),
		}
		if rel, ok := item["relationships"].(map[string]any); ok {
			if resp, ok := rel["response"].(map[string]any); ok {
				if d, ok := resp["data"].(map[string]any); ok && str(d, "id") != "" {
					r.HasResponse, r.ResponseID = true, str(d, "id")
					if ra, ok := responses[r.ResponseID]; ok {
						r.ResponseText, r.ResponseState = str(ra, "responseBody"), str(ra, "state")
					}
				}
			}
		}
		out = append(out, r)
	}
	return out, nil
}

// ReviewResponse is the developer response of one review.
type ReviewResponse struct {
	ID    string `json:"id"`
	Body  string `json:"body"`
	State string `json:"state"` // PENDING_PUBLISH | PUBLISHED
	Date  string `json:"last_modified,omitempty"`
}

// GetReview reads one customer review (404 when it does not exist).
func (c *Client) GetReview(reviewID string) (*store.Review, error) {
	var payload map[string]any
	q := url.Values{}
	q.Set("include", "response")
	if err := c.getJSON("/v1/customerReviews/"+url.PathEscape(reviewID), q, &payload); err != nil {
		return nil, err
	}
	item, _ := payload["data"].(map[string]any)
	if item == nil {
		return nil, fmt.Errorf("review %s: empty answer", reviewID)
	}
	a := attrs(item)
	r := &store.Review{ID: str(item, "id"), Store: "ios", Rating: intVal(a, "rating"), Title: str(a, "title"), Body: str(a, "body"), ReviewerName: str(a, "reviewerNickname"), Date: str(a, "createdDate"), Territory: str(a, "territory")}
	return r, nil
}

// GetReviewResponse returns the developer response of a review, nil when none.
func (c *Client) GetReviewResponse(reviewID string) (*ReviewResponse, error) {
	var payload map[string]any
	err := c.getJSON("/v1/customerReviews/"+url.PathEscape(reviewID)+"/response", nil, &payload)
	if err != nil {
		if api, ok := err.(*APIError); ok && api.Status == 404 {
			return nil, nil
		}
		return nil, err
	}
	item, _ := payload["data"].(map[string]any)
	if item == nil || str(item, "id") == "" {
		return nil, nil
	}
	a := attrs(item)
	return &ReviewResponse{ID: str(item, "id"), Body: str(a, "responseBody"), State: str(a, "state"), Date: str(a, "lastModifiedDate")}, nil
}

// CreateReviewResponse publishes a response (POST /v1/customerReviewResponses).
func (c *Client) CreateReviewResponse(reviewID, text string) (*ReviewResponse, error) {
	body := resource("customerReviewResponses", "", map[string]any{"responseBody": text},
		map[string]any{"review": relation("customerReviews", reviewID)})
	var out map[string]any
	if err := c.do("POST", "/v1/customerReviewResponses", nil, body, &out); err != nil {
		return nil, err
	}
	item, _ := out["data"].(map[string]any)
	a := attrs(item)
	return &ReviewResponse{ID: str(item, "id"), Body: str(a, "responseBody"), State: str(a, "state")}, nil
}

// DeleteReviewResponse removes a response (the API cannot edit one in place).
func (c *Client) DeleteReviewResponse(responseID string) error {
	return c.do("DELETE", "/v1/customerReviewResponses/"+url.PathEscape(responseID), nil, nil, nil)
}
