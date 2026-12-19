package seed

import (
	"context"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
)

// Client is the part of the MetaCensus API the loader writes through: the
// contract's routes, called by RPC name over library-api's route manifest.
// Every method but CreateLoginChallenge, Login and SignUp is sent with token
// as its bearer. An error wraps one of ErrInvalid, ErrUnauthenticated,
// ErrNotFound, ErrConflict or ErrUnavailable.
type Client interface {
	CreateLoginChallenge(ctx context.Context, req *v1.LoginChallengeCreateRequest) (*v1.LoginChallenge, error)
	Login(ctx context.Context, req *v1.LoginRequest) (*v1.Session, error)
	SignUp(ctx context.Context, req *v1.SignUpRequest) (*v1.Session, error)
	GetSelf(ctx context.Context, token string, req *v1.SelfGetRequest) (*v1.UserSigned, error)
	ListTopics(ctx context.Context, token string, req *v1.TopicListRequest) (*v1.TopicList, error)
	CreateTopic(ctx context.Context, token string, req *v1.TopicCreateRequest) (*v1.TopicSigned, error)
	CreatePublication(ctx context.Context, token string, req *v1.PublicationCreateRequest) (*v1.Publication, error)
	ListPublicationVersions(ctx context.Context, token string, req *v1.PublicationVersionListRequest) (*v1.PublicationVersionList, error)
	CreatePublicationVersion(ctx context.Context, token string, req *v1.PublicationVersionCreateRequest) (*v1.PublicationVersion, error)
	ListPublicationFiles(ctx context.Context, token string, req *v1.PublicationFileListRequest) (*v1.PublicationFileList, error)
	CreatePublicationFile(ctx context.Context, token string, req *v1.PublicationFileCreateRequest) (*v1.PublicationFileSigned, error)
	ListPapers(ctx context.Context, token string, req *v1.PaperListRequest) (*v1.PaperList, error)
	CreatePaper(ctx context.Context, token string, req *v1.PaperCreateRequest) (*v1.PaperSigned, error)
	ListProps(ctx context.Context, token string, req *v1.PropListRequest) (*v1.PropList, error)
	CreateProp(ctx context.Context, token string, req *v1.PropCreateRequest) (*v1.PropSigned, error)
	ListVotes(ctx context.Context, token string, req *v1.VoteListRequest) (*v1.VoteList, error)
	SetVote(ctx context.Context, token string, req *v1.VoteSetRequest) (*v1.VoteSigned, error)
	ListRuns(ctx context.Context, token string, req *v1.RunListRequest) (*v1.RunList, error)
	CreateRun(ctx context.Context, token string, req *v1.RunCreateRequest) (*v1.Run, error)
	ListVocabularies(ctx context.Context, token string, req *v1.VocabularyListRequest) (*v1.VocabularyList, error)
	CreateVocabulary(ctx context.Context, token string, req *v1.VocabularyCreateRequest) (*v1.Vocabulary, error)
	ListResults(ctx context.Context, token string, req *v1.ResultListRequest) (*v1.ResultList, error)
	GetResult(ctx context.Context, token string, req *v1.ResultGetRequest) (*v1.Result, error)
	CreateResult(ctx context.Context, token string, req *v1.ResultCreateRequest) (*v1.Result, error)
	ListReviewSets(ctx context.Context, token string, req *v1.ReviewSetListRequest) (*v1.ReviewSetList, error)
	CreateReviewSet(ctx context.Context, token string, req *v1.ReviewSetCreateRequest) (*v1.ReviewSet, error)
}
