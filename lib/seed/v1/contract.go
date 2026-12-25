package seed

// This file is the seam between the activities and library-api's records. Each
// function answers one question the activities ask of a record: which request
// adds a publication, whether a listed topic, paper or prop is the one being
// loaded, which vote a user holds, and whether two votes say the same. The
// activities read a record's fields only through these functions, so a change
// to the records' shape lands here and nowhere else.
//
// A record whose removal is set holds no content; none of these matches it.

import (
	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"google.golang.org/protobuf/proto"
)

// publicationRequest is the request that adds the publication to the API, or
// returns the one already holding its identifier: the PMID, which PubMed
// resolves with its DOI and abstract, or the DOI when there is no PMID.
func publicationRequest(p Publication) *v1.PublicationCreateRequest {
	if p.PMID != "" {
		return &v1.PublicationCreateRequest{Identifier: &v1.Identifier{Scheme: v1.Identifier_Pmid, Value: p.PMID}}
	}
	return &v1.PublicationCreateRequest{Identifier: &v1.Identifier{Scheme: v1.Identifier_Doi, Value: p.DOI}}
}

// topicMatches reports whether got is the topic want, created by the user
// whose key id is authorKeyID: the same name, signed by that key.
func topicMatches(got *v1.TopicSigned, want *v1.Topic, authorKeyID string) bool {
	return got.GetRemoval() == nil &&
		got.GetContent().GetName() == want.GetName() &&
		got.GetUserSignature().GetKeyId() == authorKeyID
}

// paperMatches reports whether got is the paper of the publication.
// The list it comes from is one topic's.
func paperMatches(got *v1.Paper, publicationID string) bool {
	return got.GetPublicationId() == publicationID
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
