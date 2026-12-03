package index

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/baldaworks/svod/internal/index/semantic"
	"github.com/baldaworks/svod/internal/source"
)

const batchSize = 16

// Embedder embeds document passages in a single compatible model space.
type Embedder interface {
	Passages(context.Context, []string) ([][]float32, error)
	PassagePrefix() string
}

type vectorPassage struct {
	path    string
	ordinal int
	text    string
	input   string
	data    []byte
}

// Rebuild prepares complete lexical and semantic data before publishing it.
// The index must have been migrated before rebuilding.
func (s Store) Rebuild(ctx context.Context, v Version, pages []source.Page, embed Embedder) error {
	if v.Source == "" || v.Revision == "" || v.Model == "" || embed == nil {
		return errors.New("index publication requires a source, revision and embedder")
	}
	var passages []vectorPassage
	for _, p := range pages {
		prefix := embed.PassagePrefix()
		prepared, err := semantic.PreparePage(ctx, semantic.Page{
			Title: p.Title, Type: p.Type, Tags: p.Tags, Description: p.Description, Body: p.Body, Prefix: prefix,
		})
		if err != nil {
			return err
		}
		if len(passages)+len(prepared.Inputs) > semantic.MaxChunks {
			return semantic.ErrProjectionCapacity
		}
		for i, input := range prepared.Inputs {
			passages = append(passages, vectorPassage{
				path: p.Path, ordinal: i, text: prepared.Evidence[i], input: strings.TrimPrefix(input, prefix),
			})
		}
	}
	dimensions := 0
	vectorBytes := 0
	for first := 0; first < len(passages); first += batchSize {
		batch := passages[first:min(first+batchSize, len(passages))]
		input := make([]string, len(batch))
		for i, p := range batch {
			input[i] = p.input
		}
		vectors, err := embed.Passages(ctx, input)
		if err != nil {
			return fmt.Errorf("embed index passages: %w", err)
		}
		if len(vectors) != len(batch) {
			return errors.New("incorrect number of index embeddings")
		}
		for i, vec := range vectors {
			if dimensions == 0 {
				dimensions = len(vec)
			}
			if len(vec) == 0 || len(vec) != dimensions {
				return errors.New("inconsistent index embedding dimensions")
			}
			batch[i].data, err = encodeVector(vec)
			if err != nil {
				return err
			}
			vectorBytes += len(batch[i].data)
			if vectorBytes > 64<<20 {
				return semantic.ErrProjectionCapacity
			}
		}
	}
	return s.publish(ctx, v, pages, passages)
}

func encodeVector(vector []float32) ([]byte, error) {
	var norm float64
	for _, x := range vector {
		v := float64(x)
		norm += v * v
	}
	if math.IsNaN(norm) || math.Abs(norm-1) > 0.001 {
		return nil, errors.New("invalid index embedding")
	}
	data := make([]byte, 4*len(vector))
	for i, x := range vector {
		binary.LittleEndian.PutUint32(data[4*i:], math.Float32bits(x))
	}
	return data, nil
}

func runePrefix(text string, limit int) string {
	for i := range text {
		if limit == 0 {
			return text[:i]
		}
		limit--
	}
	return text
}
