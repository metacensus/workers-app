package seed

// This file is the seam between the activities and the parts of library-api's
// records that are still moving: publication identifiers,
// and topic votes, members and PropSigned's author (library-api#244). Each
// function answers one question the activities ask of a record, so a contract
// change lands here and nowhere else.
//
// A record whose removal is set holds no content; none of these matches it.

import (
	"strings"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"google.golang.org/protobuf/proto"
)

// publicationRequest is the request that adds the publication to the API, or
// returns the one already holding its identifier: the DOI, lowercased as the
// contract writes it, or the PMID when the publication has no DOI.
func publicationRequest(p Publication) *v1.PublicationCreateRequest {
	if p.DOI != "" {
		return &v1.PublicationCreateRequest{Identifier: &v1.Identifier{Scheme: v1.Identifier_Doi, Value: strings.ToLower(p.DOI)}}
	}
	return &v1.PublicationCreateRequest{Identifier: &v1.Identifier{Scheme: v1.Identifier_Pmid, Value: p.PMID}}
}

// topicMatches reports whether got is the topic want, created by the user
// whose key id is authorKeyID: the same name, signed by that key.
func topicMatches(got *v1.TopicSigned, want *v1.Topic, authorKeyID string) bool {
	return got.GetRemoval() == nil &&
		got.GetContent().GetName() == want.GetName() &&
		got.GetUserSignature().GetKeyId() == authorKeyID
}

// paperMatches reports whether got is the paper that includes the publication.
// The list it comes from is one topic's.
func paperMatches(got *v1.PaperSigned, publicationID string) bool {
	return got.GetRemoval() == nil && got.GetContent().GetPublicationId() == publicationID
}

// propMatches reports whether got is the prop want, created by the user whose
// key id is authorKeyID: the same type and description, signed by that key.
// The list it comes from is one topic's.
func propMatches(got *v1.PropSigned, want *v1.Prop, authorKeyID string) bool {
	return got.GetRemoval() == nil &&
		got.GetContent().GetType() == want.GetType() &&
		got.GetContent().GetDescription() == want.GetDescription() &&
		got.GetUserSignature().GetKeyId() == authorKeyID
}

// voteOf returns the vote of the user with userID in list, or nil.
func voteOf(list *v1.VoteList, userID string) *v1.VoteSigned {
	for _, it := range list.GetItems() {
		if it.GetRemoval() == nil && it.GetContent().GetUserId() == userID {
			return it
		}
	}
	return nil
}

// voteEqual reports whether two votes' contents are the same.
func voteEqual(a, b *v1.Vote) bool {
	return proto.Equal(a, b)
}
