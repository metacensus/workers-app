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
		{name: "success - a DOI wins over a PMID, lowercased", in: Publication{DOI: "10.1200/JCO.22.00037", PMID: "36150111"}, want: &v1.Identifier{Scheme: v1.Identifier_Doi, Value: "10.1200/jco.22.00037"}},
		{name: "success - a PMID alone", in: Publication{PMID: "29152729"}, want: &v1.Identifier{Scheme: v1.Identifier_Pmid, Value: "29152729"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := publicationRequest(tt.in).GetIdentifier()
			assert.Equal(t, tt.want.GetScheme(), got.GetScheme())
			assert.Equal(t, tt.want.GetValue(), got.GetValue())
		})
	}
}
