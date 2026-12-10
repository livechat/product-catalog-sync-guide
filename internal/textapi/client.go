package textapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/livechat/product-catalog-sync-guide/internal/catalog"
	"github.com/livechat/product-catalog-sync-guide/internal/httpapi"
)

type Client struct {
	BaseURL, Auth string
	HTTP          *http.Client
}

type Job struct {
	ID      string `json:"job_id"`
	Status  string `json:"status"`
	Total   *int   `json:"total"`
	Indexed *int   `json:"indexed_count"`
	Failed  *int   `json:"failed_count"`
	Skipped *int   `json:"skipped_count"`
}

func (c *Client) Upload(ctx context.Context, data []byte) (string, error) {
	if len(data) > catalog.MaxFileSize {
		return "", fmt.Errorf("catalog exceeds upload limit")
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "products.json")
	if err != nil {
		return "", err
	}

	if _, err = part.Write(data); err != nil {
		return "", err
	}

	if err = writer.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/v1/catalogs/imports", &body)
	if err != nil {
		return "", fmt.Errorf("create upload request")
	}

	req.Header.Set("Authorization", "Basic "+c.Auth)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("upload outcome unknown (network error or timeout); check the import job or catalog in Text")
	}

	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		return "", fmt.Errorf("upload HTTP %d; no automatic retry; check credentials, limits and catalog before rerunning", res.StatusCode)
	}

	var result struct {
		ID string `json:"job_id"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&result); err != nil || !validUUID(result.ID) {
		return "", fmt.Errorf("upload accepted but no valid job_id received; check the catalog before rerunning")
	}

	return result.ID, nil
}

func (c *Client) Wait(ctx context.Context, id string, interval time.Duration, report func(Job)) (Job, error) {
	if !validUUID(id) {
		return Job{}, fmt.Errorf("invalid import job UUID")
	}

	for {
		var job Job
		if err := httpapi.Get(
			ctx,
			c.HTTP,
			strings.TrimRight(c.BaseURL, "/")+"/v1/catalogs/imports/"+url.PathEscape(id),
			http.Header{"Authorization": {"Basic " + c.Auth}},
			&job,
		); err != nil {
			return job, fmt.Errorf("cannot check import job %s: %w", id, err)
		}

		if job.ID != id {
			return job, fmt.Errorf("import status returned an unexpected job_id")
		}

		if job.Total == nil || job.Indexed == nil || job.Failed == nil || job.Skipped == nil ||
			*job.Total < 0 || *job.Indexed < 0 || *job.Failed < 0 || *job.Skipped < 0 {
			return job, fmt.Errorf("import status has missing/invalid counts")
		}

		report(job)

		switch job.Status {
		case "done":
			if *job.Failed > 0 {
				return job, fmt.Errorf("import completed with %d failed products", *job.Failed)
			}
			return job, nil
		case "failed":
			return job, fmt.Errorf("import job failed (failed_count=%d)", *job.Failed)
		case "pending", "processing":
		default:
			return job, fmt.Errorf("unknown import job status %q", job.Status)
		}

		timer := time.NewTimer(interval)

		select {
		case <-ctx.Done():
			timer.Stop()
			return job, fmt.Errorf("waiting for job %s: %w", id, ctx.Err())
		case <-timer.C:
		}
	}
}

func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}

	for i, ch := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if ch != '-' {
				return false
			}
		} else if !strings.ContainsRune("0123456789abcdefABCDEF", ch) {
			return false
		}
	}

	return true
}

func (c *Client) CatalogID(ctx context.Context) (string, bool, error) {
	var catalogs []struct {
		ID string `json:"id"`
	}
	if err := httpapi.Get(
		ctx,
		c.HTTP,
		strings.TrimRight(c.BaseURL, "/")+"/v1/catalogs",
		http.Header{"Authorization": {"Basic " + c.Auth}},
		&catalogs,
	); err != nil {
		return "", false, fmt.Errorf("cannot list catalogs: %w", err)
	}

	if len(catalogs) == 0 {
		return "", false, nil
	}

	if !validUUID(catalogs[0].ID) {
		return "", false, fmt.Errorf("catalog list returned an invalid catalog ID")
	}

	return catalogs[0].ID, true, nil
}

func (c *Client) DeleteProduct(ctx context.Context, catalogID, productID string) error {
	if !validUUID(catalogID) {
		return fmt.Errorf("invalid catalog UUID")
	}

	if err := httpapi.Send(
		ctx,
		c.HTTP,
		http.MethodDelete,
		strings.TrimRight(c.BaseURL, "/")+"/v1/catalogs/"+catalogID+"/products/"+url.PathEscape(productID),
		http.Header{"Authorization": {"Basic " + c.Auth}},
		nil,
		nil,
	); err != nil {
		return fmt.Errorf("cannot delete product %s: %w", productID, err)
	}

	return nil
}
