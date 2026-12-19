package seed

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"time"

	v1 "github.com/metacensus/library-api/go/metacensus/v1"
	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	pb "github.com/metacensus/workers-app/gen/seed/v1"
	"github.com/metacensus/workers-app/lib/seed/v1/comparanda"
)

// enginePaperPMID is the PMID an engine paper id ends in, after its author
// and year: "Author_2019_31234567".
var enginePaperPMID = regexp.MustCompile(`^.+_\d{4}_([1-9]\d{0,8})$`)

// IndexComparandaResults names the runs of the archive at the input's key:
// each top-level folder holding a manifest.json, in the archive's order.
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
	return out, nil
}

// EnsureComparandaRun: see seed.proto.
func (a *Activities) EnsureComparandaRun(ctx context.Context, in *pb.EnsureComparandaRunInput) (*pb.Loaded, error) {
	out, err := a.ensureComparandaRun(ctx, in)
	if err != nil {
		return nil, fail("ensure run", in.GetRun(), err)
	}
	return out, nil
}

func (a *Activities) ensureComparandaRun(ctx context.Context, in *pb.EnsureComparandaRunInput) (*pb.Loaded, error) {
	ds, err := a.datasets.Get(in.GetDataset())
	if err != nil {
		return nil, err
	}
	topic, err := ds.Topic(in.GetTopic())
	if err != nil {
		return nil, err
	}
	if in.GetTopicId() == "" || in.GetRun() == "" {
		return nil, fmt.Errorf("%w: a run needs its folder and a topic id", ErrInvalid)
	}
	id, err := a.identity(topic.Author)
	if err != nil {
		return nil, err
	}
	heartbeat(ctx)
	zr, err := a.archives.open(ctx, in.GetKey())
	if err != nil {
		return nil, err
	}
	heartbeat(ctx)
	folder, err := fs.Sub(zr, in.GetRun())
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	enginePapers, err := comparanda.PaperIDs(folder)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	pmids := make(map[string]string, len(enginePapers))
	byPMID := make(map[string]string, len(enginePapers))
	for _, p := range enginePapers {
		m := enginePaperPMID.FindStringSubmatch(p)
		if m == nil {
			return nil, fmt.Errorf("%w: run %s's paper %q ends in no author, year and PMID", ErrInvalid, in.GetRun(), p)
		}
		if other, ok := byPMID[m[1]]; ok {
			return nil, fmt.Errorf("%w: run %s's papers %q and %q share PMID %s", ErrInvalid, in.GetRun(), other, p, m[1])
		}
		pmids[p], byPMID[m[1]] = m[1], p
	}
	// Read once under the engine's own ids, so a folder it refuses is refused
	// before anything is written.
	heartbeat(ctx)
	own := make(map[string]string, len(enginePapers))
	for _, p := range enginePapers {
		own[p] = p
	}
	if _, err := comparanda.Read(folder, in.GetTopicId(), own); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	var files fs.FS
	if in.GetFiles() != "" {
		heartbeat(ctx)
		fz, err := a.archives.open(ctx, in.GetFiles())
		if err != nil {
			return nil, err
		}
		for _, p := range enginePapers {
			if err := checkPDF(fz, pdfPath(in.GetRun(), p)); err != nil {
				return nil, fmt.Errorf("%w: %q, run %s's paper %q: %v", ErrInvalid, in.GetFiles(), in.GetRun(), p, err)
			}
		}
		files = fz
	}
	return authenticated(ctx, a, ds, topic.Author, func(s session) (*pb.Loaded, error) {
		r := &runLoad{a: a, s: s, run: in.GetRun(), topicID: in.GetTopicId(), files: files, loaded: &pb.Loaded{}, engineOf: map[string]string{}, fileOf: map[string]string{}}
		papers := make(map[string]string, len(enginePapers))
		for _, p := range enginePapers {
			if papers[p], err = r.ensurePaper(ctx, id, p, pmids[p]); err != nil {
				return nil, err
			}
		}
		plan, err := comparanda.Read(folder, in.GetTopicId(), papers)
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

// ensurePaper adds the publication of the PMID and finds or creates the
// topic's paper including it, and returns the paper's id.
func (r *runLoad) ensurePaper(ctx context.Context, id *Identity, enginePaper, pmid string) (string, error) {
	publicationID, outcome, err := r.a.createPublication(ctx, r.s, &v1.PublicationCreateRequest{Identifier: &v1.Identifier{Scheme: v1.Identifier_Pmid, Value: pmid}})
	if err != nil {
		return "", err
	}
	r.add("publication", enginePaper, publicationID, outcome)
	paperID, outcome, err := r.a.findOrCreatePaper(ctx, r.s, id, r.topicID, publicationID)
	if err != nil {
		return "", err
	}
	r.add("paper", enginePaper, paperID, outcome)
	r.engineOf[paperID] = enginePaper
	heartbeat(ctx)
	if r.files != nil {
		fileID, err := r.ensureFile(ctx, id, enginePaper, publicationID)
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
// finds the version's file of the paper's PDF, or uploads it signed as id,
// and returns the file's id.
func (r *runLoad) ensureFile(ctx context.Context, id *Identity, enginePaper, publicationID string) (string, error) {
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
		if f.GetRemoval() == nil && f.GetContent().GetPublicationVersionId() == versionID && f.GetContent().GetSha256() == digest {
			r.add("publication-file", enginePaper, f.GetId(), pb.Outcome_OUTCOME_FOUND)
			return f.GetId(), nil
		}
	}
	heartbeat(ctx)
	content := &v1.PublicationFile{PublicationVersionId: versionID, Sha256: digest, Name: wrapperspb.String(path.Base(pdfPath(r.run, enginePaper)))}
	interp, sig, err := r.a.sign(id, content)
	if err != nil {
		return "", err
	}
	stop := heartbeatEvery(ctx, 30*time.Second) // an upload can outlast the heartbeat timeout
	got, err := r.a.client.CreatePublicationFile(ctx, r.s.token, &v1.PublicationFileCreateRequest{
		PublicationVersionId: versionID, Content: content, Interpretation: interp, UserSignature: sig, Bytes: pdf,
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
// each record the run does not hold, the run-wide set last, and reads its
// results back.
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
	plan.RunWide.RunId = r.runID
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
	if have, ok := held[runWide]; ok {
		r.add("review-set", "run", have.id, have.outcome)
	} else {
		got, err := r.a.client.CreateReviewSet(ctx, r.s.token, plan.RunWide)
		if err != nil {
			return fmt.Errorf("create the run-wide review set: %w", err)
		}
		r.add("review-set", "run", got.GetId(), pb.Outcome_OUTCOME_CREATED)
	}
	return r.readBack(ctx, plan, held)
}

// recordKey is a record's kind and its name in the run: a vocabulary's name,
// or the paper id of a result or review set.
type recordKey struct{ kind, name string }

// runWide is the review set that names no paper, which completes the run.
var runWide = recordKey{kind: "review-set"}

type heldRecord struct {
	id      string
	outcome pb.Outcome
}

// heldRecords are the plan's records the run already holds. One that differs
// in a run not yet complete is Seed.Conflict: the rest of the plan would
// complete the run with records of two loads.
func (r *runLoad) heldRecords(ctx context.Context, plan *comparanda.Plan) (map[recordKey]heldRecord, error) {
	out := map[recordKey]heldRecord{}
	var differing []string
	add := func(k recordKey, id string, same bool) {
		o := pb.Outcome_OUTCOME_FOUND
		if !same {
			o = pb.Outcome_OUTCOME_DIFFERS
			differing = append(differing, k.kind+" "+cmp.Or(r.engineOf[k.name], k.name, "run"))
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

	// compareSet adds the first held set of l's paper. Only the whole list,
	// which an empty paper id asks for, holds the run-wide set.
	compareSet := func(l *v1.ReviewSetCreateRequest) error {
		got, err := r.a.client.ListReviewSets(ctx, r.s.token, &v1.ReviewSetListRequest{TopicId: r.topicID, RunId: r.runID, PaperId: l.GetPaperId()})
		if err != nil {
			return fmt.Errorf("list review sets: %w", err)
		}
		for _, h := range got.GetItems() {
			if h.GetPaperId() == l.GetPaperId() {
				add(recordKey{"review-set", h.GetPaperId()}, h.GetId(), proto.Equal(h, &v1.ReviewSet{
					Id: h.GetId(), Recorded: h.GetRecorded(), TopicId: l.GetTopicId(), RunId: l.GetRunId(), PaperId: l.GetPaperId(), ReviewItems: l.GetReviewItems(),
				}))
				break
			}
		}
		return nil
	}
	for _, p := range plan.Papers {
		if err := compareSet(p.ReviewSet); err != nil {
			return nil, err
		}
	}
	// A run lacking any other record has no run-wide set.
	if len(out) == len(plan.Vocabularies)+2*len(plan.Papers) {
		if err := compareSet(plan.RunWide); err != nil {
			return nil, err
		}
	}
	if _, complete := out[runWide]; !complete && len(differing) > 0 {
		return nil, fmt.Errorf("%w: run %s is not complete, and holds records other than its load's, which needs a new run name: %s", ErrConflict, plan.Run.GetName(), strings.Join(differing, ", "))
	}
	return out, nil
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
			r.runID = it.GetId()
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
// extracted paper, each with the plan's rows but where it is known to differ.
func (r *runLoad) readBack(ctx context.Context, plan *comparanda.Plan, held map[recordKey]heldRecord) error {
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
		if held[recordKey{"result", p.Result.GetPaperId()}].outcome == pb.Outcome_OUTCOME_DIFFERS {
			continue
		}
		if got, want := rows[p.Result.GetPaperId()], len(p.Result.GetRows()); int(got) != want {
			return fmt.Errorf("%w: run %s holds %d rows of paper %s, and its folder %d", ErrInvalid, r.run, got, p.Result.GetPaperId(), want)
		}
	}
	return nil
}
