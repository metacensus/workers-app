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

// runRead is one run folder of an archive and the dataset whose topic it
// records into.
type runRead struct {
	ds          *Dataset
	author      string
	run         *comparanda.Run
	identifiers map[string]*v1.Identifier
	// read is each extracted paper's folder, once readRunWhole reads them.
	read []*comparanda.Paper
}

// readRun reads the run-level files of in's run folder, refusing a folder
// that is not a finished run's.
func (a *Activities) readRun(ctx context.Context, in *pb.ComparandaRunInput) (*runRead, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, err
	}
	if in.GetTopicId() == "" || in.GetRun() == "" {
		return nil, fmt.Errorf("%w: a run needs its folder and a topic id", ErrInvalid)
	}
	heartbeat(ctx)
	zr, err := a.archives.open(ctx, in.GetKey())
	if err != nil {
		return nil, err
	}
	topic, err := releaseTopic(ds, zr, in.GetTopic())
	if err != nil {
		return nil, err
	}
	heartbeat(ctx)
	folder, err := fs.Sub(zr, in.GetRun())
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	rr := &runRead{ds: ds, author: topic.Author}
	if rr.run, err = comparanda.ReadRun(folder); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if rr.identifiers, err = rr.run.Identifiers(); err != nil {
		return nil, fmt.Errorf("%w: run %s: %v", ErrInvalid, in.GetRun(), err)
	}
	return rr, nil
}

// readRunWhole is readRun, then each extracted paper's folder.
func (a *Activities) readRunWhole(ctx context.Context, in *pb.ComparandaRunInput) (*runRead, error) {
	rr, err := a.readRun(ctx, in)
	if err != nil {
		return nil, err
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

// plan is the run's plan in in's topic, under in's name when it names one,
// each paper under its id in papers.
func (rr *runRead) plan(in *pb.ComparandaRunInput, papers map[string]string) (*comparanda.Plan, error) {
	plan, err := rr.run.Plan(in.GetTopicId(), papers, rr.read)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if in.GetName() != "" {
		plan.Run.Name = in.GetName()
	}
	return plan, nil
}

// ownPlan is plan with each paper under its engine id, as a load does before
// the topic's ids are known: a paper's records carry no other paper's id.
func (rr *runRead) ownPlan(in *pb.ComparandaRunInput) (*comparanda.Plan, error) {
	own := make(map[string]string, len(rr.run.Papers))
	for _, p := range rr.run.Papers {
		own[p.Key] = p.Key
	}
	return rr.plan(in, own)
}

// itemIDs are the ids items hold of kind for each of the run's papers, by
// its engine id. A paper without one is Seed.Invalid.
func (rr *runRead) itemIDs(run, kind string, items []*pb.Ensured) (map[string]string, error) {
	held := make(map[string]string, len(items))
	for _, it := range items {
		held[it.GetKey()] = it.GetId()
	}
	out := make(map[string]string, len(rr.run.Papers))
	for _, p := range rr.run.Papers {
		if out[p.Key] = held[kind+"/"+run+"/"+p.Key]; out[p.Key] == "" {
			return nil, fmt.Errorf("%w: run %s's paper %q has no %s id", ErrInvalid, run, p.Key, kind)
		}
	}
	return out, nil
}

// CheckComparandaRun: see seed.proto.
func (a *Activities) CheckComparandaRun(ctx context.Context, in *pb.ComparandaRunInput) (*pb.ComparandaRunIndex, error) {
	out, err := a.checkComparandaRun(ctx, in)
	if err != nil {
		return nil, fail("check run", in.GetRun(), err)
	}
	return out, nil
}

func (a *Activities) checkComparandaRun(ctx context.Context, in *pb.ComparandaRunInput) (*pb.ComparandaRunIndex, error) {
	rr, err := a.readRunWhole(ctx, in)
	if err != nil {
		return nil, err
	}
	if _, err := rr.ownPlan(in); err != nil {
		return nil, err
	}
	if in.GetFiles() != "" {
		heartbeat(ctx)
		fz, err := a.archives.open(ctx, in.GetFiles())
		if err != nil {
			return nil, err
		}
		for _, p := range rr.run.Papers {
			if err := checkPDF(fz, pdfPath(in.GetRun(), p.Key)); err != nil {
				return nil, fmt.Errorf("%w: %q, run %s's paper %q: %v", ErrInvalid, in.GetFiles(), in.GetRun(), p.Key, err)
			}
		}
	}
	out := &pb.ComparandaRunIndex{}
	for _, p := range rr.run.Papers {
		out.Papers = append(out.Papers, p.Key)
		if p.Extracted {
			out.Extracted = append(out.Extracted, p.Key)
		}
	}
	return out, nil
}

// EnsureComparandaPaper: see seed.proto.
func (a *Activities) EnsureComparandaPaper(ctx context.Context, in *pb.ComparandaPaperInput) (*pb.Loaded, error) {
	out, err := a.ensureComparandaPaper(ctx, in)
	if err != nil {
		return nil, fail("ensure paper", in.GetPaper(), err)
	}
	return out, nil
}

func (a *Activities) ensureComparandaPaper(ctx context.Context, in *pb.ComparandaPaperInput) (*pb.Loaded, error) {
	run := in.GetRun()
	rr, err := a.readRun(ctx, run)
	if err != nil {
		return nil, err
	}
	identifier, ok := rr.identifiers[in.GetPaper()]
	if !ok {
		return nil, fmt.Errorf("%w: run %s holds no paper %q", ErrInvalid, run.GetRun(), in.GetPaper())
	}
	var files fs.FS
	if run.GetFiles() != "" {
		heartbeat(ctx)
		if files, err = a.archives.open(ctx, run.GetFiles()); err != nil {
			return nil, err
		}
	}
	return authenticated(ctx, a, rr.ds, rr.author, func(s session) (*pb.Loaded, error) {
		r := &runLoad{a: a, s: s, run: run.GetRun(), topicID: run.GetTopicId(), files: files, loaded: &pb.Loaded{}}
		if err := r.ensurePaper(ctx, in.GetPaper(), identifier); err != nil {
			return nil, err
		}
		return r.loaded, nil
	})
}

// EnsureComparandaRun: see seed.proto.
func (a *Activities) EnsureComparandaRun(ctx context.Context, in *pb.ComparandaRunPapersInput) (*pb.Loaded, error) {
	out, err := a.ensureComparandaRun(ctx, in)
	if err != nil {
		return nil, fail("ensure run", in.GetRun().GetRun(), err)
	}
	return out, nil
}

func (a *Activities) ensureComparandaRun(ctx context.Context, in *pb.ComparandaRunPapersInput) (*pb.Loaded, error) {
	run := in.GetRun()
	rr, err := a.readRunWhole(ctx, run)
	if err != nil {
		return nil, err
	}
	papers, err := rr.itemIDs(run.GetRun(), "paper", in.GetPapers())
	if err != nil {
		return nil, err
	}
	plan, err := rr.plan(run, papers)
	if err != nil {
		return nil, err
	}
	if run.GetFiles() != "" {
		files, err := rr.itemIDs(run.GetRun(), "publication-file", in.GetPapers())
		if err != nil {
			return nil, err
		}
		for i, rp := range plan.Run.GetPapers() {
			rp.PublicationFileId = files[rr.run.Papers[i].Key]
		}
	}
	// The run's, and those of the papers it did not extract.
	warnings := warningsOf(ctx, run.GetRun(), plan.Warnings, func(w comparanda.Warning) bool {
		return w.Paper == "" || !slices.Contains(rr.run.Papers, comparanda.RunPaper{Key: w.Paper, Extracted: true})
	})
	return authenticated(ctx, a, rr.ds, rr.author, func(s session) (*pb.Loaded, error) {
		r := &runLoad{a: a, s: s, run: run.GetRun(), topicID: run.GetTopicId(), loaded: &pb.Loaded{Warnings: warnings}}
		if err := r.recordRun(ctx, plan); err != nil {
			return nil, err
		}
		return r.loaded, nil
	})
}

// EnsureComparandaPaperRecords: see seed.proto.
func (a *Activities) EnsureComparandaPaperRecords(ctx context.Context, in *pb.ComparandaPaperRecordsInput) (*pb.Loaded, error) {
	out, err := a.ensureComparandaPaperRecords(ctx, in)
	if err != nil {
		return nil, fail("ensure paper records", in.GetPaper(), err)
	}
	return out, nil
}

func (a *Activities) ensureComparandaPaperRecords(ctx context.Context, in *pb.ComparandaPaperRecordsInput) (*pb.Loaded, error) {
	if in.GetRunId() == "" || in.GetPaperId() == "" {
		return nil, fmt.Errorf("%w: a paper's records need the run's id and the paper's", ErrInvalid)
	}
	run, key := in.GetRun(), in.GetPaper()
	rr, err := a.readRunWhole(ctx, run)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(rr.run.Papers, comparanda.RunPaper{Key: key, Extracted: true}) {
		return nil, fmt.Errorf("%w: run %s extracted no paper %q", ErrInvalid, run.GetRun(), key)
	}
	plan, err := rr.ownPlan(run)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(plan.Papers, func(p comparanda.PaperRecords) bool { return p.Result.GetPaperId() == key })
	p := plan.Papers[i]
	p.Result.TopicId, p.Result.RunId, p.Result.PaperId = run.GetTopicId(), in.GetRunId(), in.GetPaperId()
	p.ReviewSet.RunId, p.ReviewSet.PaperId = in.GetRunId(), in.GetPaperId()
	warnings := warningsOf(ctx, run.GetRun(), plan.Warnings, func(w comparanda.Warning) bool { return w.Paper == key })
	return authenticated(ctx, a, rr.ds, rr.author, func(s session) (*pb.Loaded, error) {
		r := &runLoad{a: a, s: s, run: run.GetRun(), topicID: run.GetTopicId(), runID: in.GetRunId(),
			loaded: &pb.Loaded{Warnings: warnings}, engineOf: map[string]string{in.GetPaperId(): key}}
		held, err := r.heldRun(ctx)
		if err != nil {
			return nil, err
		}
		r.sealed = held.GetSeal() != nil
		if err := r.recordPaper(ctx, plan.Run.GetName(), p); err != nil {
			return nil, err
		}
		return r.loaded, nil
	})
}

// SealComparandaRun: see seed.proto.
func (a *Activities) SealComparandaRun(ctx context.Context, in *pb.SealComparandaRunInput) (*pb.Ensured, error) {
	out, err := a.sealComparandaRun(ctx, in)
	if err != nil {
		return nil, fail("seal run", in.GetRun().GetRun(), err)
	}
	return out, nil
}

func (a *Activities) sealComparandaRun(ctx context.Context, in *pb.SealComparandaRunInput) (*pb.Ensured, error) {
	if in.GetRunId() == "" {
		return nil, fmt.Errorf("%w: a seal needs the run's id", ErrInvalid)
	}
	run := in.GetRun()
	rr, err := a.readRunWhole(ctx, run)
	if err != nil {
		return nil, err
	}
	papers, err := rr.itemIDs(run.GetRun(), "paper", in.GetPapers())
	if err != nil {
		return nil, err
	}
	plan, err := rr.plan(run, papers)
	if err != nil {
		return nil, err
	}
	plan.RunWide.RunId = in.GetRunId()
	return authenticated(ctx, a, rr.ds, rr.author, func(s session) (*pb.Ensured, error) {
		r := &runLoad{a: a, s: s, run: run.GetRun(), topicID: run.GetTopicId(), runID: in.GetRunId()}
		id, outcome, err := r.seal(ctx, plan)
		if err != nil {
			return nil, err
		}
		return ensured("review-set", r.run+"/run", id, outcome), nil
	})
}

// warningsOf are the plan's warnings keep keeps, logged, under their dataset
// keys: the run's, or its paper's.
func warningsOf(ctx context.Context, run string, ws []comparanda.Warning, keep func(comparanda.Warning) bool) []*pb.Warning {
	ws = slices.DeleteFunc(slices.Clone(ws), func(w comparanda.Warning) bool { return !keep(w) })
	if len(ws) > 0 && activity.IsActivity(ctx) {
		activity.GetLogger(ctx).Warn("the run holds what the contract takes only in part", "run", run, "warnings", ws)
	}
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
// topic's paper including it, then, when r names files, the paper's file.
func (r *runLoad) ensurePaper(ctx context.Context, enginePaper string, identifier *v1.Identifier) error {
	publicationID, outcome, err := r.a.createPublication(ctx, r.s, &v1.PublicationCreateRequest{Identifier: identifier})
	if err != nil {
		return err
	}
	r.add("publication", enginePaper, publicationID, outcome)
	paperID, outcome, err := r.a.findOrCreatePaper(ctx, r.s, r.topicID, publicationID)
	if err != nil {
		return err
	}
	r.add("paper", enginePaper, paperID, outcome)
	heartbeat(ctx)
	if r.files == nil {
		return nil
	}
	return r.ensureFile(ctx, enginePaper, publicationID)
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
// finds the version's file of the paper's PDF, or uploads it.
func (r *runLoad) ensureFile(ctx context.Context, enginePaper, publicationID string) error {
	pdf, err := fs.ReadFile(r.files, pdfPath(r.run, enginePaper))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	versions, err := r.a.client.ListPublicationVersions(ctx, r.s.token, &v1.PublicationVersionListRequest{PublicationId: publicationID})
	if err != nil {
		return fmt.Errorf("list publication versions: %w", err)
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
			return fmt.Errorf("create publication version: %w", err)
		}
		versionID = got.GetId()
		r.add("publication-version", enginePaper, versionID, pb.Outcome_OUTCOME_CREATED)
	}
	sum := sha256.Sum256(pdf)
	digest := hex.EncodeToString(sum[:])
	held, err := r.a.client.ListPublicationFiles(ctx, r.s.token, &v1.PublicationFileListRequest{PublicationId: publicationID})
	if err != nil {
		return fmt.Errorf("list publication files: %w", err)
	}
	for _, f := range held.GetItems() {
		if f.GetPublicationVersionId() == versionID && f.GetSha256() == digest {
			r.add("publication-file", enginePaper, f.GetId(), pb.Outcome_OUTCOME_FOUND)
			return nil
		}
	}
	heartbeat(ctx)
	stop := heartbeatEvery(ctx, 30*time.Second) // an upload can outlast the heartbeat timeout
	got, err := r.a.client.CreatePublicationFile(ctx, r.s.token, &v1.PublicationFileCreateRequest{
		PublicationVersionId: versionID, Name: wrapperspb.String(path.Base(pdfPath(r.run, enginePaper))), Bytes: pdf,
	})
	stop()
	if err != nil {
		return fmt.Errorf("create publication file: %w", err)
	}
	r.add("publication-file", enginePaper, got.GetId(), pb.Outcome_OUTCOME_CREATED)
	heartbeat(ctx)
	return nil
}

// recordRun finds the run by name and recorder, or creates it, then each of
// its vocabularies.
func (r *runLoad) recordRun(ctx context.Context, plan *comparanda.Plan) error {
	stop := heartbeatEvery(ctx, 30*time.Second) // a run's vocabularies can outlast the heartbeat timeout
	defer stop()
	if err := r.ensureRun(ctx, plan.Run); err != nil {
		return err
	}
	for _, v := range plan.Vocabularies {
		v.TopicId, v.RunId = r.topicID, r.runID
	}
	held, err := r.heldRecords(ctx, plan.Run.GetName(), plan.Vocabularies, nil)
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
	return nil
}

// recordPaper finds or creates the paper's result, then its review set, in
// the run of r's id, named run.
func (r *runLoad) recordPaper(ctx context.Context, run string, p comparanda.PaperRecords) error {
	stop := heartbeatEvery(ctx, 30*time.Second) // a paper's records can outlast the heartbeat timeout
	defer stop()
	held, err := r.heldRecords(ctx, run, nil, []comparanda.PaperRecords{p})
	if err != nil {
		return err
	}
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
		return nil
	}
	got, err := r.a.client.CreateReviewSet(ctx, r.s.token, p.ReviewSet)
	if err != nil {
		return fmt.Errorf("create the review set of %s: %w", key, err)
	}
	r.add("review-set", key, got.GetId(), pb.Outcome_OUTCOME_CREATED)
	return nil
}

// recordKey is a record's kind and its name in the run: a vocabulary's name,
// or the paper id of a result or review set.
type recordKey struct{ kind, name string }

type heldRecord struct {
	id      string
	outcome pb.Outcome
}

// heldRecords are the vocabularies and papers' records the run named run
// already holds. One that differs in a run not yet sealed is Seed.Conflict:
// the rest of the load would seal the run with records of two loads.
func (r *runLoad) heldRecords(ctx context.Context, run string, vocabularies []*v1.VocabularyCreateRequest, papers []comparanda.PaperRecords) (map[recordKey]heldRecord, error) {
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

	for _, v := range vocabularies {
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

	for _, p := range papers {
		l := p.Result
		results, err := r.a.client.ListResults(ctx, r.s.token, &v1.ResultListRequest{TopicId: r.topicID, RunId: r.runID, PaperId: l.GetPaperId()})
		if err != nil {
			return nil, fmt.Errorf("list results: %w", err)
		}
		for _, it := range results.GetItems() {
			if it.GetPaperId() != l.GetPaperId() {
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
			break
		}
		h, err := r.heldSet(ctx, p.ReviewSet.GetPaperId())
		if err != nil {
			return nil, err
		}
		if h != nil {
			add(recordKey{"review-set", h.GetPaperId()}, h.GetId(), sameSet(h, p.ReviewSet))
		}
	}
	if !r.sealed && len(differing) > 0 {
		return nil, fmt.Errorf("%w: run %s is not sealed, and holds records other than its load's, which needs a new run name: %s", ErrConflict, run, strings.Join(differing, ", "))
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

// heldRun is the topic's run of r's id; Seed.Invalid when it holds none.
func (r *runLoad) heldRun(ctx context.Context) (*v1.Run, error) {
	runs, err := r.a.client.ListRuns(ctx, r.s.token, &v1.RunListRequest{TopicId: r.topicID})
	if err != nil {
		return nil, fmt.Errorf("list runs: %w", err)
	}
	i := slices.IndexFunc(runs.GetItems(), func(it *v1.Run) bool { return it.GetId() == r.runID })
	if i < 0 {
		return nil, fmt.Errorf("%w: topic %s holds no run %s", ErrNotFound, r.topicID, r.runID)
	}
	return runs.GetItems()[i], nil
}

// seal finds the run of r's id. In a sealed run it compares the run-wide set
// with the plan's; in any other it reads the results back, then creates the
// set. It returns the set's id and what it did.
func (r *runLoad) seal(ctx context.Context, plan *comparanda.Plan) (string, pb.Outcome, error) {
	run, err := r.heldRun(ctx)
	if err != nil {
		return "", 0, err
	}
	if run.GetSeal() != nil {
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
