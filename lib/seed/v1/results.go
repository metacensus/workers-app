package seed

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	"github.com/metacensus/workers-app/lib/seed/v1/comparanda"
)

// IndexComparandaResults names the runs of the archive at the input's key,
// each top-level folder holding a manifest.json, in the archive's order, and
// the topic its topic.json defines.
func (a *Activities) IndexComparandaResults(ctx context.Context, in *pb.IndexComparandaResultsInput) (*pb.ComparandaResultsIndex, error) {
	out, err := a.indexComparandaResults(ctx, in)
	if err != nil {
		return nil, fail("index results", in.GetKey(), err)
	}
	return out, nil
}

func (a *Activities) indexComparandaResults(ctx context.Context, in *pb.IndexComparandaResultsInput) (*pb.ComparandaResultsIndex, error) {
	zr, err := a.archives.open(ctx, in.GetKey())
	if err != nil {
		return nil, err
	}
	entries, err := fs.ReadDir(zr, ".")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	out := &pb.ComparandaResultsIndex{}
	for _, e := range entries {
		if _, err := fs.Stat(zr, path.Join(e.Name(), "manifest.json")); e.IsDir() && err == nil {
			out.Runs = append(out.Runs, e.Name())
		}
	}
	if len(out.Runs) == 0 {
		return nil, fmt.Errorf("%w: %q holds no run folder", ErrInvalid, in.GetKey())
	}
	topic, err := topicOfRelease(zr)
	if err != nil {
		return nil, err
	}
	if topic != nil {
		out.Topic = &pb.TopicEntry{Key: topic.Key, Author: topic.Author}
	}
	return out, nil
}

// releaseTopicFile is where a release archive defines its own topic, as one
// entry of a dataset's topics.json.
const releaseTopicFile = "topic.json"

// topicOfRelease is the topic the release's topic.json defines, or nil when
// it holds none. ErrInvalid when the entry breaks a rule of topics.json's or
// names no author; that the author is a user of the load is the workflow's to
// check.
func topicOfRelease(release fs.FS) (*Topic, error) {
	b, err := fs.ReadFile(release, releaseTopicFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrInvalid, releaseTopicFile, err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r record
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrInvalid, releaseTopicFile, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%w: %s: data after the topic", ErrInvalid, releaseTopicFile)
	}
	v := &validator{}
	v.keys(releaseTopicFile, []record{r})
	if r.Author == "" {
		v.fail(releaseTopicFile, r.Key, "author is empty")
	}
	topic := topicOf(v, releaseTopicFile, r)
	if len(v.errs) > 0 {
		return nil, errors.Join(v.errs...)
	}
	return &topic, nil
}

// releaseTopic is the topic of key: the one release defines, when it is not
// nil and defines one, and key must then be its key; else the dataset's.
func releaseTopic(ds *Dataset, release fs.FS, key string) (Topic, error) {
	if release != nil {
		topic, err := topicOfRelease(release)
		if err != nil {
			return Topic{}, err
		}
		if topic != nil {
			if topic.Key != key {
				return Topic{}, fmt.Errorf("%w: the release defines topic %q, not %q", ErrInvalid, topic.Key, key)
			}
			return *topic, nil
		}
	}
	return ds.Topic(key)
}

// runRead is one run folder of an archive, read whole, and the dataset whose
// topic it records into.
type runRead struct {
	ds          *Dataset
	author      string
	run         *comparanda.Run
	identifiers map[string]*v1.Identifier
	// read is each extracted paper's folder.
	read []*comparanda.Paper
}

// readRun reads the run folder of the archive at key, refusing a folder that
// is not a finished run's, whole.
func (a *Activities) readRun(ctx context.Context, dataset, topicKey, key, run, topicID string) (*runRead, error) {
	ds, err := a.datasets.Get(dataset)
	if err != nil {
		return nil, err
	}
	if topicID == "" || run == "" {
		return nil, fmt.Errorf("%w: a run needs its folder and a topic id", ErrInvalid)
	}
	heartbeat(ctx)
	zr, err := a.archives.open(ctx, key)
	if err != nil {
		return nil, err
	}
	topic, err := releaseTopic(ds, zr, topicKey)
	if err != nil {
		return nil, err
	}
	heartbeat(ctx)
	folder, err := fs.Sub(zr, run)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	rr := &runRead{ds: ds, author: topic.Author}
	if rr.run, err = comparanda.ReadRun(folder); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if rr.identifiers, err = rr.run.Identifiers(); err != nil {
		return nil, fmt.Errorf("%w: run %s: %v", ErrInvalid, run, err)
	}
	for _, p := range rr.run.Papers {
		if !p.Extracted {
			continue
		}
		heartbeat(ctx)
		pr, err := rr.run.ReadPaper(p.Key)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		rr.read = append(rr.read, pr)
	}
	return rr, nil
}

// CheckComparandaRun: see seed.proto.
func (a *Activities) CheckComparandaRun(ctx context.Context, in *pb.ComparandaRunInput) error {
	if err := a.checkComparandaRun(ctx, in); err != nil {
		return fail("check run", in.GetRun(), err)
	}
	return nil
}

func (a *Activities) checkComparandaRun(ctx context.Context, in *pb.ComparandaRunInput) error {
	rr, err := a.readRun(ctx, in.GetDataset(), in.GetTopic(), in.GetKey(), in.GetRun(), in.GetTopicId())
	if err != nil {
		return err
	}
	// Planned under the engine's own ids, a folder Plan refuses is refused
	// before anything is written.
	own := make(map[string]string, len(rr.run.Papers))
	for _, p := range rr.run.Papers {
		own[p.Key] = p.Key
	}
	if _, err := rr.run.Plan(in.GetTopicId(), own, rr.read); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if in.GetFiles() == "" {
		return nil
	}
	heartbeat(ctx)
	fz, err := a.archives.open(ctx, in.GetFiles())
	if err != nil {
		return err
	}
	for _, p := range rr.run.Papers {
		if err := checkPDF(fz, pdfPath(in.GetRun(), p.Key)); err != nil {
			return fmt.Errorf("%w: %q, run %s's paper %q: %v", ErrInvalid, in.GetFiles(), in.GetRun(), p.Key, err)
		}
	}
	return nil
}

// EnsureComparandaRun: see seed.proto.
func (a *Activities) EnsureComparandaRun(ctx context.Context, in *pb.ComparandaRunInput) (*pb.Loaded, error) {
	out, err := a.ensureComparandaRun(ctx, in)
	if err != nil {
		return nil, fail("ensure run", in.GetRun(), err)
	}
	return out, nil
}

func (a *Activities) ensureComparandaRun(ctx context.Context, in *pb.ComparandaRunInput) (*pb.Loaded, error) {
	rr, err := a.readRun(ctx, in.GetDataset(), in.GetTopic(), in.GetKey(), in.GetRun(), in.GetTopicId())
	if err != nil {
		return nil, err
	}
	var files fs.FS
	if in.GetFiles() != "" {
		heartbeat(ctx)
		if files, err = a.archives.open(ctx, in.GetFiles()); err != nil {
			return nil, err
		}
	}
	return authenticated(ctx, a, rr.ds, rr.author, func(s session) (*pb.Loaded, error) {
		r := &runLoad{a: a, s: s, run: in.GetRun(), topicID: in.GetTopicId(), files: files, loaded: &pb.Loaded{}, engineOf: map[string]string{}, fileOf: map[string]string{}}
		papers := make(map[string]string, len(rr.run.Papers))
		for _, p := range rr.run.Papers {
			if papers[p.Key], err = r.ensurePaper(ctx, p.Key, rr.identifiers[p.Key]); err != nil {
				return nil, err
			}
		}
		plan, err := rr.run.Plan(in.GetTopicId(), papers, rr.read)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if in.GetName() != "" {
			plan.Run.Name = in.GetName()
		}
		for _, rp := range plan.Run.GetPapers() {
			rp.PublicationFileId = r.fileOf[rp.GetPaperId()]
		}
		r.loaded.Warnings = warningsOf(in.GetRun(), plan.Warnings)
		if len(plan.Warnings) > 0 && activity.IsActivity(ctx) {
			activity.GetLogger(ctx).Warn("the run holds what the contract takes only in part", "run", in.GetRun(), "warnings", plan.Warnings)
		}
		if err := r.record(ctx, plan); err != nil {
			return nil, err
		}
		return r.loaded, nil
	})
}

// SealComparandaRun: see seed.proto.
func (a *Activities) SealComparandaRun(ctx context.Context, in *pb.SealComparandaRunInput) (*pb.Ensured, error) {
	out, err := a.sealComparandaRun(ctx, in)
	if err != nil {
		return nil, fail("seal run", in.GetRun(), err)
	}
	return out, nil
}

func (a *Activities) sealComparandaRun(ctx context.Context, in *pb.SealComparandaRunInput) (*pb.Ensured, error) {
	if in.GetRunId() == "" {
		return nil, fmt.Errorf("%w: a seal needs the run's id", ErrInvalid)
	}
	rr, err := a.readRun(ctx, in.GetDataset(), in.GetTopic(), in.GetKey(), in.GetRun(), in.GetTopicId())
	if err != nil {
		return nil, err
	}
	ids := make(map[string]string, len(in.GetPapers()))
	for _, p := range in.GetPapers() {
		ids[p.GetKey()] = p.GetId()
	}
	papers := make(map[string]string, len(rr.run.Papers))
	for _, p := range rr.run.Papers {
		if papers[p.Key] = ids["paper/"+in.GetRun()+"/"+p.Key]; papers[p.Key] == "" {
			return nil, fmt.Errorf("%w: run %s's paper %q has no id", ErrInvalid, in.GetRun(), p.Key)
		}
	}
	plan, err := rr.run.Plan(in.GetTopicId(), papers, rr.read)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	plan.RunWide.RunId = in.GetRunId()
	return authenticated(ctx, a, rr.ds, rr.author, func(s session) (*pb.Ensured, error) {
		r := &runLoad{a: a, s: s, run: in.GetRun(), topicID: in.GetTopicId(), runID: in.GetRunId()}
		id, outcome, err := r.seal(ctx, plan)
		if err != nil {
			return nil, err
		}
		return ensured("review-set", r.run+"/run", id, outcome), nil
	})
}

// warningsOf are the plan's warnings under their dataset keys: the run's, or
// its paper's.
func warningsOf(run string, ws []comparanda.Warning) []*pb.Warning {
	var out []*pb.Warning
	for _, w := range ws {
		key := run
		if w.Paper != "" {
			key += "/" + w.Paper
		}
		out = append(out, &pb.Warning{Key: key, What: w.What, Count: uint32(w.Count)})
	}
	return out
}

// runLoad is one run's load in its recorder's session, and what it did.
type runLoad struct {
	a       *Activities
	s       session
	run     string
	topicID string
	runID   string
	// sealed is whether the run holds its run-wide set.
	sealed bool
	// files holds each paper's PDF at pdfPath; nil when the load names none.
	files  fs.FS
	loaded *pb.Loaded
	// engineOf is each paper's engine id, by the topic's paper id.
	engineOf map[string]string
	// fileOf is each paper's publication file id, by the topic's paper id;
	// empty when the load names no files.
	fileOf map[string]string
}

func (r *runLoad) add(kind, key, id string, outcome pb.Outcome) {
	r.loaded.Items = append(r.loaded.Items, ensured(kind, r.run+"/"+key, id, outcome))
}

func heartbeat(ctx context.Context) {
	if activity.IsActivity(ctx) {
		activity.RecordHeartbeat(ctx)
	}
}

// heartbeatEvery heartbeats each interval until the returned stop is called.
func heartbeatEvery(ctx context.Context, interval time.Duration) (stop func()) {
	done := make(chan struct{})
	t := time.NewTicker(interval)
	go func() {
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				heartbeat(ctx)
			}
		}
	}()
	return func() { close(done) }
}

// ensurePaper adds the publication of the identifier and finds or creates the
// topic's paper including it, and returns the paper's id.
func (r *runLoad) ensurePaper(ctx context.Context, enginePaper string, identifier *v1.Identifier) (string, error) {
	publicationID, outcome, err := r.a.createPublication(ctx, r.s, &v1.PublicationCreateRequest{Identifier: identifier})
	if err != nil {
		return "", err
	}
	r.add("publication", enginePaper, publicationID, outcome)
	paperID, outcome, err := r.a.findOrCreatePaper(ctx, r.s, r.topicID, publicationID)
	if err != nil {
		return "", err
	}
	r.add("paper", enginePaper, paperID, outcome)
	r.engineOf[paperID] = enginePaper
	heartbeat(ctx)
	if r.files != nil {
		fileID, err := r.ensureFile(ctx, enginePaper, publicationID)
		if err != nil {
			return "", err
		}
		r.fileOf[paperID] = fileID
	}
	return paperID, nil
}

// maxFile is the API's cap on a publication file's bytes.
const maxFile = 32 << 20

// checkPDF refuses what the API would: no file at p, one over maxFile, or
// one that does not open as a PDF.
func checkPDF(files fs.FS, p string) error {
	info, err := fs.Stat(files, p)
	if err != nil {
		return errors.New("no PDF")
	}
	if info.Size() > maxFile {
		return fmt.Errorf("its PDF is over %d bytes", maxFile)
	}
	f, err := files.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, 5)
	if _, err := io.ReadFull(f, head); err != nil || string(head) != "%PDF-" {
		return errors.New("its file is not a PDF")
	}
	return nil
}

// pdfPath is the path of an engine paper's PDF in a files archive.
func pdfPath(run, enginePaper string) string {
	return path.Join(run, enginePaper+".pdf")
}

// ensureFile finds the publication's version of record, or creates it, then
// finds the version's file of the paper's PDF, or uploads it,
// and returns the file's id.
func (r *runLoad) ensureFile(ctx context.Context, enginePaper, publicationID string) (string, error) {
	pdf, err := fs.ReadFile(r.files, pdfPath(r.run, enginePaper))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	versions, err := r.a.client.ListPublicationVersions(ctx, r.s.token, &v1.PublicationVersionListRequest{PublicationId: publicationID})
	if err != nil {
		return "", fmt.Errorf("list publication versions: %w", err)
	}
	versionID := ""
	for _, v := range versions.GetItems() {
		if v.GetStage() == v1.PublicationVersion_VersionOfRecord {
			versionID = v.GetId()
			break
		}
	}
	if versionID != "" {
		r.add("publication-version", enginePaper, versionID, pb.Outcome_OUTCOME_FOUND)
	} else {
		got, err := r.a.client.CreatePublicationVersion(ctx, r.s.token, &v1.PublicationVersionCreateRequest{PublicationId: publicationID, Stage: v1.PublicationVersion_VersionOfRecord})
		if err != nil {
			return "", fmt.Errorf("create publication version: %w", err)
		}
		versionID = got.GetId()
		r.add("publication-version", enginePaper, versionID, pb.Outcome_OUTCOME_CREATED)
	}
	sum := sha256.Sum256(pdf)
	digest := hex.EncodeToString(sum[:])
	held, err := r.a.client.ListPublicationFiles(ctx, r.s.token, &v1.PublicationFileListRequest{PublicationId: publicationID})
	if err != nil {
		return "", fmt.Errorf("list publication files: %w", err)
	}
	for _, f := range held.GetItems() {
		if f.GetPublicationVersionId() == versionID && f.GetSha256() == digest {
			r.add("publication-file", enginePaper, f.GetId(), pb.Outcome_OUTCOME_FOUND)
			return f.GetId(), nil
		}
	}
	heartbeat(ctx)
	stop := heartbeatEvery(ctx, 30*time.Second) // an upload can outlast the heartbeat timeout
	got, err := r.a.client.CreatePublicationFile(ctx, r.s.token, &v1.PublicationFileCreateRequest{
		PublicationVersionId: versionID, Name: wrapperspb.String(path.Base(pdfPath(r.run, enginePaper))), Bytes: pdf,
	})
	stop()
	if err != nil {
		return "", fmt.Errorf("create publication file: %w", err)
	}
	r.add("publication-file", enginePaper, got.GetId(), pb.Outcome_OUTCOME_CREATED)
	heartbeat(ctx)
	return got.GetId(), nil
}

// record finds the run by name and recorder, or creates it, then creates
// each record but the run-wide set the run does not hold.
func (r *runLoad) record(ctx context.Context, plan *comparanda.Plan) error {
	stop := heartbeatEvery(ctx, 30*time.Second) // a whole run's records can outlast the heartbeat timeout
	defer stop()
	if err := r.ensureRun(ctx, plan.Run); err != nil {
		return err
	}
	for _, v := range plan.Vocabularies {
		v.TopicId, v.RunId = r.topicID, r.runID
	}
	for _, p := range plan.Papers {
		p.Result.TopicId, p.Result.RunId = r.topicID, r.runID
		p.ReviewSet.RunId = r.runID
	}
	held, err := r.heldRecords(ctx, plan)
	if err != nil {
		return err
	}
	for _, v := range plan.Vocabularies {
		if have, ok := held[recordKey{"vocabulary", v.GetName()}]; ok {
			r.add("vocabulary", v.GetName(), have.id, have.outcome)
			continue
		}
		got, err := r.a.client.CreateVocabulary(ctx, r.s.token, v)
		if err != nil {
			return fmt.Errorf("create vocabulary %s: %w", v.GetName(), err)
		}
		r.add("vocabulary", v.GetName(), got.GetId(), pb.Outcome_OUTCOME_CREATED)
	}
	for _, p := range plan.Papers {
		paperID, key := p.Result.GetPaperId(), r.engineOf[p.Result.GetPaperId()]
		if have, ok := held[recordKey{"result", paperID}]; ok {
			r.add("result", key, have.id, have.outcome)
		} else {
			got, err := r.a.client.CreateResult(ctx, r.s.token, p.Result)
			if err != nil {
				return fmt.Errorf("create the result of %s: %w", key, err)
			}
			r.add("result", key, got.GetId(), pb.Outcome_OUTCOME_CREATED)
		}
		if have, ok := held[recordKey{"review-set", paperID}]; ok {
			r.add("review-set", key, have.id, have.outcome)
			continue
		}
		got, err := r.a.client.CreateReviewSet(ctx, r.s.token, p.ReviewSet)
		if err != nil {
			return fmt.Errorf("create the review set of %s: %w", key, err)
		}
		r.add("review-set", key, got.GetId(), pb.Outcome_OUTCOME_CREATED)
	}
	return nil
}

// recordKey is a record's kind and its name in the run: a vocabulary's name,
// or the paper id of a result or review set.
type recordKey struct{ kind, name string }

type heldRecord struct {
	id      string
	outcome pb.Outcome
}

// heldRecords are the plan's records the run already holds. One that differs
// in a run not yet sealed is Seed.Conflict: the rest of the plan would seal
// the run with records of two loads.
func (r *runLoad) heldRecords(ctx context.Context, plan *comparanda.Plan) (map[recordKey]heldRecord, error) {
	out := map[recordKey]heldRecord{}
	var differing []string
	add := func(k recordKey, id string, same bool) {
		o := pb.Outcome_OUTCOME_FOUND
		if !same {
			o = pb.Outcome_OUTCOME_DIFFERS
			differing = append(differing, k.kind+" "+cmp.Or(r.engineOf[k.name], k.name))
		}
		out[k] = heldRecord{id: id, outcome: o}
	}

	for _, v := range plan.Vocabularies {
		got, err := r.a.client.ListVocabularies(ctx, r.s.token, &v1.VocabularyListRequest{TopicId: r.topicID, RunId: r.runID, Name: v.GetName()})
		if err != nil {
			return nil, fmt.Errorf("list vocabularies: %w", err)
		}
		if len(got.GetItems()) > 0 {
			h := got.GetItems()[0]
			add(recordKey{"vocabulary", h.GetName()}, h.GetId(), proto.Equal(h, &v1.Vocabulary{
				Id: h.GetId(), Recorded: h.GetRecorded(), TopicId: v.GetTopicId(), RunId: v.GetRunId(), Name: v.GetName(), Version: v.GetVersion(),
				Sha256: v.GetSha256(), Closed: v.GetClosed(), Authority: v.GetAuthority(), Entries: v.GetEntries(), Retired: v.GetRetired(),
			}))
		}
	}

	results, err := r.a.client.ListResults(ctx, r.s.token, &v1.ResultListRequest{TopicId: r.topicID, RunId: r.runID})
	if err != nil {
		return nil, fmt.Errorf("list results: %w", err)
	}
	loadResult := map[string]*v1.ResultCreateRequest{}
	for _, p := range plan.Papers {
		loadResult[p.Result.GetPaperId()] = p.Result
	}
	for _, it := range results.GetItems() {
		l, ok := loadResult[it.GetPaperId()]
		if !ok {
			continue
		}
		h, err := r.a.client.GetResult(ctx, r.s.token, &v1.ResultGetRequest{TopicId: r.topicID, RunId: r.runID, ResultId: it.GetId()})
		if err != nil {
			return nil, fmt.Errorf("get the result of %s: %w", r.engineOf[it.GetPaperId()], err)
		}
		add(recordKey{"result", it.GetPaperId()}, it.GetId(), proto.Equal(h, &v1.Result{
			Id: h.GetId(), Recorded: h.GetRecorded(), TopicId: l.GetTopicId(), RunId: l.GetRunId(), PaperId: l.GetPaperId(),
			SchemaVersion: l.GetSchemaVersion(), Evidence: l.GetEvidence(), Rows: l.GetRows(),
		}))
	}

	for _, p := range plan.Papers {
		h, err := r.heldSet(ctx, p.ReviewSet.GetPaperId())
		if err != nil {
			return nil, err
		}
		if h != nil {
			add(recordKey{"review-set", h.GetPaperId()}, h.GetId(), sameSet(h, p.ReviewSet))
		}
	}
	if !r.sealed && len(differing) > 0 {
		return nil, fmt.Errorf("%w: run %s is not sealed, and holds records other than its load's, which needs a new run name: %s", ErrConflict, plan.Run.GetName(), strings.Join(differing, ", "))
	}
	return out, nil
}

// heldSet is the run's first review set of the paper, nil when it holds none;
// an empty paper id asks for the run-wide set.
func (r *runLoad) heldSet(ctx context.Context, paperID string) (*v1.ReviewSet, error) {
	got, err := r.a.client.ListReviewSets(ctx, r.s.token, &v1.ReviewSetListRequest{TopicId: r.topicID, RunId: r.runID, PaperId: paperID})
	if err != nil {
		return nil, fmt.Errorf("list review sets: %w", err)
	}
	for _, h := range got.GetItems() {
		if h.GetPaperId() == paperID {
			return h, nil
		}
	}
	return nil, nil
}

// sameSet is whether the held set h is the one l would create.
func sameSet(h *v1.ReviewSet, l *v1.ReviewSetCreateRequest) bool {
	return proto.Equal(h, &v1.ReviewSet{
		Id: h.GetId(), Recorded: h.GetRecorded(), TopicId: l.GetTopicId(), RunId: l.GetRunId(), PaperId: l.GetPaperId(), ReviewItems: l.GetReviewItems(),
	})
}

// seal finds the run of r's id. In a sealed run it compares the run-wide set
// with the plan's; in any other it reads the results back, then creates the
// set. It returns the set's id and what it did.
func (r *runLoad) seal(ctx context.Context, plan *comparanda.Plan) (string, pb.Outcome, error) {
	runs, err := r.a.client.ListRuns(ctx, r.s.token, &v1.RunListRequest{TopicId: r.topicID})
	if err != nil {
		return "", 0, fmt.Errorf("list runs: %w", err)
	}
	i := slices.IndexFunc(runs.GetItems(), func(it *v1.Run) bool { return it.GetId() == r.runID })
	if i < 0 {
		return "", 0, fmt.Errorf("%w: topic %s holds no run %s", ErrNotFound, r.topicID, r.runID)
	}
	if runs.GetItems()[i].GetSeal() != nil {
		h, err := r.heldSet(ctx, "")
		if err != nil {
			return "", 0, err
		}
		if h == nil {
			return "", 0, fmt.Errorf("%w: run %s is sealed and holds no run-wide set", ErrInvalid, r.run)
		}
		if !sameSet(h, plan.RunWide) {
			return h.GetId(), pb.Outcome_OUTCOME_DIFFERS, nil
		}
		return h.GetId(), pb.Outcome_OUTCOME_FOUND, nil
	}
	if err := r.readBack(ctx, plan); err != nil {
		return "", 0, err
	}
	stop := heartbeatEvery(ctx, 30*time.Second) // sealing a run can outlast the heartbeat timeout
	got, err := r.a.client.CreateReviewSet(ctx, r.s.token, plan.RunWide)
	stop()
	if err != nil {
		return "", 0, fmt.Errorf("create the run-wide review set: %w", err)
	}
	return got.GetId(), pb.Outcome_OUTCOME_CREATED, nil
}

// ensureRun finds the topic's run of the plan's name that the recorder
// recorded, or creates it. A found run holding another engine, roles, pins,
// frames or papers than req, each paper's file id among them, is
// Seed.Conflict: a run is written once, so a release never reuses a run's name.
func (r *runLoad) ensureRun(ctx context.Context, req *v1.RunCreateRequest) error {
	runs, err := r.a.client.ListRuns(ctx, r.s.token, &v1.RunListRequest{TopicId: r.topicID})
	if err != nil {
		return fmt.Errorf("list runs: %w", err)
	}
	for _, it := range runs.GetItems() {
		if it.GetName() == req.GetName() && it.GetUserId() == r.s.userID {
			held := &v1.RunCreateRequest{
				TopicId: req.GetTopicId(), Name: it.GetName(), Engine: it.GetEngine(), Roles: it.GetRoles(),
				Papers: it.GetPapers(), Pins: it.GetPins(), Frames: it.GetFrames(),
			}
			if !proto.Equal(held, req) {
				return fmt.Errorf("%w: run %s holds another engine, roles, pins, frames or papers than its load", ErrConflict, req.GetName())
			}
			r.runID, r.sealed = it.GetId(), it.GetSeal() != nil
			r.add("run", "run", r.runID, pb.Outcome_OUTCOME_FOUND)
			return nil
		}
	}
	got, err := r.a.client.CreateRun(ctx, r.s.token, req)
	if err != nil {
		return fmt.Errorf("create run: %w", err)
	}
	r.runID = got.GetId()
	r.add("run", "run", r.runID, pb.Outcome_OUTCOME_CREATED)
	return nil
}

// readBack lists the run's results and refuses unless it holds one per
// extracted paper, each with the plan's rows.
func (r *runLoad) readBack(ctx context.Context, plan *comparanda.Plan) error {
	results, err := r.a.client.ListResults(ctx, r.s.token, &v1.ResultListRequest{TopicId: r.topicID, RunId: r.runID})
	if err != nil {
		return fmt.Errorf("read back results: %w", err)
	}
	rows := make(map[string]uint32, len(results.GetItems()))
	for _, it := range results.GetItems() {
		rows[it.GetPaperId()] = it.GetRows()
	}
	if len(rows) != len(plan.Papers) {
		return fmt.Errorf("%w: run %s holds %d results, and its folder %d", ErrInvalid, r.run, len(rows), len(plan.Papers))
	}
	for _, p := range plan.Papers {
		if got, want := rows[p.Result.GetPaperId()], len(p.Result.GetRows()); int(got) != want {
			return fmt.Errorf("%w: run %s holds %d rows of paper %s, and its folder %d", ErrInvalid, r.run, got, p.Result.GetPaperId(), want)
		}
	}
	return nil
}
