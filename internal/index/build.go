package index

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/baldaworks/svod/internal/source"
)

const (
	batchSize    = 16
	passageRunes = 1200
	passageStep  = 1080
)

// Embedder embeds document passages in a single compatible model space.
type Embedder interface {
	Passages(context.Context, []string) ([][]float32, error)
}

type vectorPassage struct {
	path    string
	ordinal int
	text    string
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
		if err := ctx.Err(); err != nil {
			return err
		}
		body := []rune(strings.TrimSpace(p.Body))
		for from, ordinal := 0, 0; ; from, ordinal = from+passageStep, ordinal+1 {
			to := min(from+passageRunes, len(body))
			passages = append(passages, vectorPassage{path: p.Path, ordinal: ordinal, text: string(body[from:to])})
			if to == len(body) {
				break
			}
		}
	}
	prefix := make(map[string]string, len(pages))
	for _, p := range pages {
		prefix[p.Path] = runePrefix(strings.Join([]string{p.Title, p.Description, strings.Join(p.Tags, " ")}, "\n"), 300)
	}
	dimensions := 0
	for first := 0; first < len(passages); first += batchSize {
		batch := passages[first:min(first+batchSize, len(passages))]
		input := make([]string, len(batch))
		for i, p := range batch {
			input[i] = prefix[p.path] + "\n" + p.text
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
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return nil, errors.New("invalid index embedding")
	}
	norm = math.Sqrt(norm)
	data := make([]byte, 4*len(vector))
	for i, x := range vector {
		binary.LittleEndian.PutUint32(data[4*i:], math.Float32bits(float32(float64(x)/norm)))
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
