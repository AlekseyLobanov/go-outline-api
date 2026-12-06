package outline

import (
	"context"
	"errors"
	"fmt"
	"iter"

	"github.com/AlekseyLobanov/go-outline-api/raw"
)

// PageRequest identifies an offset page. A zero Limit selects Outline's default.
type PageRequest struct {
	Offset int `json:"offset"`
	Limit  int `json:"limit,omitempty"`
}

// Page contains one result batch. Total is nil when the server omitted it.
type Page[T any] struct {
	Items  []T
	Offset int
	Limit  int
	Total  *int
}

func pageCall[T any](ctx context.Context, rpc *raw.Client, op string, body any, req PageRequest) (*Page[T], error) {
	if req.Offset < 0 || req.Limit < 0 {
		return nil, errors.New("outline: negative pagination parameter")
	}
	var result struct {
		Data       *[]T `json:"data"`
		Pagination struct {
			Offset int  `json:"offset"`
			Limit  int  `json:"limit"`
			Total  *int `json:"total"`
		} `json:"pagination"`
	}
	if err := rpc.Call(ctx, op, body, &result); err != nil {
		return nil, err
	}
	if result.Data == nil || result.Pagination.Limit <= 0 || result.Pagination.Offset != req.Offset {
		return nil, fmt.Errorf("outline: %s returned invalid pagination at offset %d", op, req.Offset)
	}
	return &Page[T]{Items: *result.Data, Offset: result.Pagination.Offset, Limit: result.Pagination.Limit, Total: result.Pagination.Total}, nil
}

func pages[T any](ctx context.Context, size int, fetch func(PageRequest) (*Page[T], error)) iter.Seq2[T, error] {
	return func(yield func(T, error) bool) {
		var zero T
		req := PageRequest{Limit: size}
		for {
			if err := ctx.Err(); err != nil {
				yield(zero, err)
				return
			}
			page, err := fetch(req)
			if err != nil {
				yield(zero, err)
				return
			}
			for _, item := range page.Items {
				if err := ctx.Err(); err != nil {
					yield(zero, err)
					return
				}
				if !yield(item, nil) {
					return
				}
			}
			count := len(page.Items)
			if count == 0 {
				return
			}
			next := page.Offset + page.Limit
			if next <= page.Offset {
				yield(zero, errors.New("outline: invalid next offset"))
				return
			}
			if page.Total != nil {
				if next >= *page.Total {
					return
				}
			} else if count < page.Limit {
				return
			}
			req.Offset = next
		}
	}
}

// Collection is an Outline collection visible to the caller.
type Collection struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

// Node is one entry of the collection's ordered document tree.
type Node struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Children []Node `json:"children"`
}

// CollectionsService reads collection listings and document trees.
type CollectionsService struct{ rpc *raw.Client }

// ListPage returns one page of accessible collections.
func (s CollectionsService) ListPage(ctx context.Context, req PageRequest) (*Page[Collection], error) {
	return pageCall[Collection](ctx, s.rpc, "collections.list", req, req)
}

// List lazily iterates all accessible collections using the server's page size.
func (s CollectionsService) List(ctx context.Context) iter.Seq2[Collection, error] {
	return pages(ctx, 0, func(req PageRequest) (*Page[Collection], error) { return s.ListPage(ctx, req) })
}

// Tree retrieves the complete navigation tree in one request.
func (s CollectionsService) Tree(ctx context.Context, id string) ([]Node, error) {
	data, err := dataCall[[]Node](ctx, s.rpc, "collections.documents", idRequest{ID: id})
	if err != nil {
		return nil, err
	}
	return *data, nil
}
