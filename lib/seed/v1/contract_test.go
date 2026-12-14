package seed

import (
	"testing"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"github.com/stretchr/testify/assert"
)

func TestPublicationRequest(t *testing.T) {
	tests := []struct {
		name string
		in   Publication
		want *v1.Identifier
	}{
		{name: "success - a PMID wins over a DOI", in: Publication{DOI: "10.1016/x", PMID: "12345678"}, want: &v1.Identifier{Scheme: v1.Identifier_Pmid, Value: "12345678"}},
		{name: "success - a DOI alone", in: Publication{DOI: "10.1016/x"}, want: &v1.Identifier{Scheme: v1.Identifier_Doi, Value: "10.1016/x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := publicationRequest(tt.in).GetIdentifier()
			assert.Equal(t, tt.want.GetScheme(), got.GetScheme())
			assert.Equal(t, tt.want.GetValue(), got.GetValue())
		})
	}
}
