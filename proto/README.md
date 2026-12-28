# Table of Contents

- [seed.v1](#seed-v1)
  - Services
    - [seed.v1.Seed](#seed-v1-seed)
      - [Workflows](#seed-v1-seed-workflows)
        - [seed.v1.LoadDataset](#seed-v1-loaddataset-workflow)
        - [seed.v1.LoadUsers](#seed-v1-loadusers-workflow)
        - [seed.v1.LoadTopics](#seed-v1-loadtopics-workflow)
        - [seed.v1.LoadPublicationsAndPapers](#seed-v1-loadpublicationsandpapers-workflow)
        - [seed.v1.LoadPropsAndVotes](#seed-v1-loadpropsandvotes-workflow)
        - [seed.v1.LoadComparandaResults](#seed-v1-loadcomparandaresults-workflow)
        - [seed.v1.LoadComparandaRun](#seed-v1-loadcomparandarun-workflow)
      - [Activities](#seed-v1-seed-activities)
        - [seed.v1.IndexDataset](#seed-v1-indexdataset-activity)
        - [seed.v1.EnsureUser](#seed-v1-ensureuser-activity)
        - [seed.v1.EnsureTopic](#seed-v1-ensuretopic-activity)
        - [seed.v1.EnsurePublication](#seed-v1-ensurepublication-activity)
        - [seed.v1.EnsurePaper](#seed-v1-ensurepaper-activity)
        - [seed.v1.EnsureProp](#seed-v1-ensureprop-activity)
        - [seed.v1.SetVote](#seed-v1-setvote-activity)
        - [seed.v1.IndexComparandaResults](#seed-v1-indexcomparandaresults-activity)
        - [seed.v1.CheckComparandaRun](#seed-v1-checkcomparandarun-activity)
        - [seed.v1.EnsureComparandaPaper](#seed-v1-ensurecomparandapaper-activity)
        - [seed.v1.EnsureComparandaRun](#seed-v1-ensurecomparandarun-activity)
        - [seed.v1.EnsureComparandaPaperRecords](#seed-v1-ensurecomparandapaperrecords-activity)
        - [seed.v1.SealComparandaRun](#seed-v1-sealcomparandarun-activity)
  - Messages
    - [seed.v1.ComparandaPaperInput](#seed-v1-comparandapaperinput)
    - [seed.v1.ComparandaPaperRecordsInput](#seed-v1-comparandapaperrecordsinput)
    - [seed.v1.ComparandaResults](#seed-v1-comparandaresults)
    - [seed.v1.ComparandaResults.RunNamesEntry](#seed-v1-comparandaresults-runnamesentry)
    - [seed.v1.ComparandaResultsIndex](#seed-v1-comparandaresultsindex)
    - [seed.v1.ComparandaRunIndex](#seed-v1-comparandarunindex)
    - [seed.v1.ComparandaRunInput](#seed-v1-comparandaruninput)
    - [seed.v1.ComparandaRunPapersInput](#seed-v1-comparandarunpapersinput)
    - [seed.v1.DatasetIndex](#seed-v1-datasetindex)
    - [seed.v1.EnsureInput](#seed-v1-ensureinput)
    - [seed.v1.EnsurePaperInput](#seed-v1-ensurepaperinput)
    - [seed.v1.EnsurePropInput](#seed-v1-ensurepropinput)
    - [seed.v1.EnsurePublicationInput](#seed-v1-ensurepublicationinput)
    - [seed.v1.EnsureTopicInput](#seed-v1-ensuretopicinput)
    - [seed.v1.Ensured](#seed-v1-ensured)
    - [seed.v1.Environment](#seed-v1-environment)
    - [seed.v1.IndexComparandaResultsInput](#seed-v1-indexcomparandaresultsinput)
    - [seed.v1.IndexDatasetInput](#seed-v1-indexdatasetinput)
    - [seed.v1.LoadComparandaResultsInput](#seed-v1-loadcomparandaresultsinput)
    - [seed.v1.LoadDatasetInput](#seed-v1-loaddatasetinput)
    - [seed.v1.LoadDatasetOutput](#seed-v1-loaddatasetoutput)
    - [seed.v1.LoadPropsAndVotesInput](#seed-v1-loadpropsandvotesinput)
    - [seed.v1.LoadPublicationsAndPapersInput](#seed-v1-loadpublicationsandpapersinput)
    - [seed.v1.LoadTopicsInput](#seed-v1-loadtopicsinput)
    - [seed.v1.LoadUsersInput](#seed-v1-loadusersinput)
    - [seed.v1.Loaded](#seed-v1-loaded)
    - [seed.v1.Outcome](#seed-v1-outcome)
    - [seed.v1.PaperEntry](#seed-v1-paperentry)
    - [seed.v1.PropEntry](#seed-v1-propentry)
    - [seed.v1.PublicationEntry](#seed-v1-publicationentry)
    - [seed.v1.SealComparandaRunInput](#seed-v1-sealcomparandaruninput)
    - [seed.v1.SetVoteInput](#seed-v1-setvoteinput)
    - [seed.v1.TopicEntry](#seed-v1-topicentry)
    - [seed.v1.VoteEntry](#seed-v1-voteentry)
    - [seed.v1.Warning](#seed-v1-warning)

<a name="seed-v1"></a>
# seed.v1

<a name="seed-v1-services"></a>
## Services

<a name="seed-v1-seed"></a>
## seed.v1.Seed

<pre>
Seed loads a versioned dataset into the environment its worker serves,
through that environment's public API routes, as the simulated users the
dataset names. The worker's environment, API URL, signing origin and seed
secret are injected at start; inputs carry a dataset version and the keys
and server ids of records, never a secret or a record's content.

Every activity is idempotent: find-or-create, or an upsert that writes only
when the stored record differs. A run onto a loaded environment writes
nothing, and a failed run is finished by starting it again.

Error types: Seed.WrongEnvironment, Seed.UnknownDataset, Seed.UnknownKey,
Seed.Invalid (the API's 400 and 413) and Seed.Conflict (the API's 409: an email
held under a key the seed secret no longer derives) are non-retryable;
Seed.Unavailable (a 5xx or no answer) is retried, ten attempts over about
five minutes, before it fails the load. A 401 signs in again inside the
activity once before it fails.
</pre>

<a name="seed-v1-seed-workflows"></a>
### Workflows

---
<a name="seed-v1-loaddataset-workflow"></a>
### seed.v1.LoadDataset

<pre>
LoadDataset loads one dataset version: users, then topics, then
publications and papers beside props and votes, then Comparanda's
results when the input names them. Its id is a constant because a
namespace is one environment, so one load runs there at a time.
</pre>

**Input:** [seed.v1.LoadDatasetInput](#seed-v1-loaddatasetinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
A directory of the worker's datasets, datasets/<dataset>/.<br>

json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>environment</td>
<td><a href="#seed-v1-environment">seed.v1.Environment</a></td>
<td><pre>
json_name: environment
go_name: Environment</pre></td>
</tr><tr>
<td>exclude_users</td>
<td>string</td>
<td><pre>
The dataset keys of the users a review rejected. The load drops each, and
every record that is or depends on one: their topics, papers, props and
votes, what is on a dropped topic, and a publication only dropped papers
include. A key that is not one of the dataset's users fails the load.<br>

json_name: excludeUsers
go_name: ExcludeUsers</pre></td>
</tr><tr>
<td>results</td>
<td><a href="#seed-v1-comparandaresults">seed.v1.ComparandaResults</a></td>
<td><pre>
Comparanda's results to load after the dataset; none when unset.<br>

json_name: results
go_name: Results</pre></td>
</tr>
</table>

**Output:** [seed.v1.LoadDatasetOutput](#seed-v1-loaddatasetoutput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>excluded</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
The records the load dropped, each OUTCOME_EXCLUDED with no id.<br>

json_name: excluded
go_name: Excluded</pre></td>
</tr><tr>
<td>papers</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
Publications and papers.<br>

json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>props</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
Props and votes.<br>

json_name: props
go_name: Props</pre></td>
</tr><tr>
<td>results</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
As LoadComparandaResults' output.<br>

json_name: results
go_name: Results</pre></td>
</tr><tr>
<td>topics</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
The dataset's topics, then the release's when it defines one.<br>

json_name: topics
go_name: Topics</pre></td>
</tr><tr>
<td>users</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
json_name: users
go_name: Users</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>execution_timeout</td><td>1 hour</td></tr>
<tr><td>id</td><td><pre><code>seed/load</code></pre></td></tr>
<tr><td>id_reuse_policy</td><td><pre><code>WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE</code></pre></td></tr>
</table>

---
<a name="seed-v1-loadusers-workflow"></a>
### seed.v1.LoadUsers

<pre>
LoadUsers signs each user in, or signs it up.
</pre>

**Input:** [seed.v1.LoadUsersInput](#seed-v1-loadusersinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>users</td>
<td>string</td>
<td><pre>
json_name: users
go_name: Users</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>id</td><td><pre><code>seed/load/users</code></pre></td></tr>
<tr><td>id_reuse_policy</td><td><pre><code>WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE</code></pre></td></tr>
</table>

---
<a name="seed-v1-loadtopics-workflow"></a>
### seed.v1.LoadTopics

<pre>
LoadTopics finds or creates each topic, signed by its author.
</pre>

**Input:** [seed.v1.LoadTopicsInput](#seed-v1-loadtopicsinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>topics</td>
<td>string</td>
<td><pre>
json_name: topics
go_name: Topics</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>id</td><td><pre><code>seed/load/topics</code></pre></td></tr>
<tr><td>id_reuse_policy</td><td><pre><code>WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE</code></pre></td></tr>
</table>

---
<a name="seed-v1-loadpublicationsandpapers-workflow"></a>
### seed.v1.LoadPublicationsAndPapers

<pre>
LoadPublicationsAndPapers adds each publication by its DOI or PMID, then
finds or creates each paper that includes one in a topic.
</pre>

**Input:** [seed.v1.LoadPublicationsAndPapersInput](#seed-v1-loadpublicationsandpapersinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>papers</td>
<td><a href="#seed-v1-paperentry">seed.v1.PaperEntry</a></td>
<td><pre>
json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>publications</td>
<td><a href="#seed-v1-publicationentry">seed.v1.PublicationEntry</a></td>
<td><pre>
json_name: publications
go_name: Publications</pre></td>
</tr><tr>
<td>topics</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
LoadTopics' output, which resolves each paper's topic.<br>

json_name: topics
go_name: Topics</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>id</td><td><pre><code>seed/load/papers</code></pre></td></tr>
<tr><td>id_reuse_policy</td><td><pre><code>WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE</code></pre></td></tr>
</table>

---
<a name="seed-v1-loadpropsandvotes-workflow"></a>
### seed.v1.LoadPropsAndVotes

<pre>
LoadPropsAndVotes finds or creates each prop, then sets each vote.
</pre>

**Input:** [seed.v1.LoadPropsAndVotesInput](#seed-v1-loadpropsandvotesinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>props</td>
<td><a href="#seed-v1-propentry">seed.v1.PropEntry</a></td>
<td><pre>
json_name: props
go_name: Props</pre></td>
</tr><tr>
<td>topics</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
json_name: topics
go_name: Topics</pre></td>
</tr><tr>
<td>votes</td>
<td><a href="#seed-v1-voteentry">seed.v1.VoteEntry</a></td>
<td><pre>
json_name: votes
go_name: Votes</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>id</td><td><pre><code>seed/load/props</code></pre></td></tr>
<tr><td>id_reuse_policy</td><td><pre><code>WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE</code></pre></td></tr>
</table>

---
<a name="seed-v1-loadcomparandaresults-workflow"></a>
### seed.v1.LoadComparandaResults

<pre>
LoadComparandaResults records each run of a release archive of
Comparanda's results in the release's topic, as the topic's author:
one LoadComparandaRun child per run, in the archive's order, one at a
time, since runs of a release share papers. A run that fails does not
stop the next; a cancellation stops at once. Once every run is done, a
load in which any failed fails non-retryably, with the first failed run's
error type, a message naming each failed run with its error, and the
Loaded of the runs that loaded as its details.
</pre>

**Input:** [seed.v1.LoadComparandaResultsInput](#seed-v1-loadcomparandaresultsinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>index</td>
<td><a href="#seed-v1-comparandaresultsindex">seed.v1.ComparandaResultsIndex</a></td>
<td><pre>
IndexComparandaResults' output, read before the load's first write.<br>

json_name: index
go_name: Index</pre></td>
</tr><tr>
<td>results</td>
<td><a href="#seed-v1-comparandaresults">seed.v1.ComparandaResults</a></td>
<td><pre>
json_name: results
go_name: Results</pre></td>
</tr><tr>
<td>topics</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
LoadTopics' output, which resolves the topic.<br>

json_name: topics
go_name: Topics</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>id</td><td><pre><code>seed/load/results</code></pre></td></tr>
<tr><td>id_reuse_policy</td><td><pre><code>WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE</code></pre></td></tr>
</table>

---
<a name="seed-v1-loadcomparandarun-workflow"></a>
### seed.v1.LoadComparandaRun

<pre>
LoadComparandaRun records one run of the archive: CheckComparandaRun,
then EnsureComparandaPaper for each of the run's papers, then
EnsureComparandaRun, then EnsureComparandaPaperRecords for each paper it
extracted, then SealComparandaRun, one activity at a time. A paper that
fails does not stop the next of its phase; once the phase is done, the
run fails non-retryably with the first failed paper's error type and a
message naming each failed paper with its error, and is not sealed. A
cancellation stops at once. Its id is its folder's, so a rerun after a
failure completes the run it left unsealed.
</pre>

**Input:** [seed.v1.ComparandaRunInput](#seed-v1-comparandaruninput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>files</td>
<td>string</td>
<td><pre>
As ComparandaResults.files.<br>

json_name: files
go_name: Files</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
As ComparandaResults.key.<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>name</td>
<td>string</td>
<td><pre>
The run's name; empty for its manifest's, as ComparandaResults.run_names.<br>

json_name: name
go_name: Name</pre></td>
</tr><tr>
<td>run</td>
<td>string</td>
<td><pre>
The run's folder in the archive.<br>

json_name: run
go_name: Run</pre></td>
</tr><tr>
<td>topic</td>
<td>string</td>
<td><pre>
The topic's key: the release's when it defines one, else
ComparandaResults.topic.<br>

json_name: topic
go_name: Topic</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>id</td><td><pre><code>seed/load/results/${! run }</code></pre></td></tr>
<tr><td>id_reuse_policy</td><td><pre><code>WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE</code></pre></td></tr>
</table>    

<a name="seed-v1-seed-activities"></a>
### Activities

---
<a name="seed-v1-indexdataset-activity"></a>
### seed.v1.IndexDataset

<pre>
IndexDataset reads the dataset the worker was built with and returns the
keys and references of what a load writes: every record but the excluded
users and what depends on them, which it lists. Seed.UnknownDataset when
the worker holds no such version, Seed.UnknownKey when an excluded key is
not one of its users.
</pre>

**Input:** [seed.v1.IndexDatasetInput](#seed-v1-indexdatasetinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>exclude_users</td>
<td>string</td>
<td><pre>
As LoadDatasetInput.exclude_users.<br>

json_name: excludeUsers
go_name: ExcludeUsers</pre></td>
</tr>
</table>

**Output:** [seed.v1.DatasetIndex](#seed-v1-datasetindex)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>excluded</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
One entry per dropped record, in file order: key "<kind>/<key>", no id,
OUTCOME_EXCLUDED.<br>

json_name: excluded
go_name: Excluded</pre></td>
</tr><tr>
<td>papers</td>
<td><a href="#seed-v1-paperentry">seed.v1.PaperEntry</a></td>
<td><pre>
json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>props</td>
<td><a href="#seed-v1-propentry">seed.v1.PropEntry</a></td>
<td><pre>
json_name: props
go_name: Props</pre></td>
</tr><tr>
<td>publications</td>
<td><a href="#seed-v1-publicationentry">seed.v1.PublicationEntry</a></td>
<td><pre>
json_name: publications
go_name: Publications</pre></td>
</tr><tr>
<td>topics</td>
<td>string</td>
<td><pre>
json_name: topics
go_name: Topics</pre></td>
</tr><tr>
<td>users</td>
<td>string</td>
<td><pre>
json_name: users
go_name: Users</pre></td>
</tr><tr>
<td>votes</td>
<td><a href="#seed-v1-voteentry">seed.v1.VoteEntry</a></td>
<td><pre>
json_name: votes
go_name: Votes</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>start_to_close_timeout</td><td>30 seconds</td></tr>
</table> 

---
<a name="seed-v1-ensureuser-activity"></a>
### seed.v1.EnsureUser

<pre>
EnsureUser signs in with an assertion from the key derived for the user,
over a fresh LoginChallenge, and signs up, enrolling that key, only when
sign-in answers 401.
</pre>

**Input:** [seed.v1.EnsureInput](#seed-v1-ensureinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr>
</table>

**Output:** [seed.v1.Ensured](#seed-v1-ensured)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>id</td>
<td>string</td>
<td><pre>
The server's id; empty for a vote, which is keyed by its prop and voter.<br>

json_name: id
go_name: Id</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The kind and the dataset's key: "user/dana".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>outcome</td>
<td><a href="#seed-v1-outcome">seed.v1.Outcome</a></td>
<td><pre>
json_name: outcome
go_name: Outcome</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>start_to_close_timeout</td><td>1 minute</td></tr>
</table> 

---
<a name="seed-v1-ensuretopic-activity"></a>
### seed.v1.EnsureTopic

<pre>
EnsureTopic lists the topics and matches the topic's name and its
author's key id; it creates the topic, signed by the author, only when
none matches. The topic is the dataset's, or the release's when the input
names one.
</pre>

**Input:** [seed.v1.EnsureTopicInput](#seed-v1-ensuretopicinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The topic's key.<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>release</td>
<td>string</td>
<td><pre>
As ComparandaResults.key: when set, the topic is the one the archive's
topic.json defines, and key must be its key.<br>

json_name: release
go_name: Release</pre></td>
</tr>
</table>

**Output:** [seed.v1.Ensured](#seed-v1-ensured)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>id</td>
<td>string</td>
<td><pre>
The server's id; empty for a vote, which is keyed by its prop and voter.<br>

json_name: id
go_name: Id</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The kind and the dataset's key: "user/dana".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>outcome</td>
<td><a href="#seed-v1-outcome">seed.v1.Outcome</a></td>
<td><pre>
json_name: outcome
go_name: Outcome</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>start_to_close_timeout</td><td>1 minute</td></tr>
</table> 

---
<a name="seed-v1-ensurepublication-activity"></a>
### seed.v1.EnsurePublication

<pre>
EnsurePublication posts the DOI or PMID, signed in as the user the input
names; the API returns the publication already holding either one, and
asks its bibliographic provider only when none does.
</pre>

**Input:** [seed.v1.EnsurePublicationInput](#seed-v1-ensurepublicationinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>as_user</td>
<td>string</td>
<td><pre>
The dataset key of the user to sign in as.<br>

json_name: asUser
go_name: AsUser</pre></td>
</tr><tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr>
</table>

**Output:** [seed.v1.Ensured](#seed-v1-ensured)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>id</td>
<td>string</td>
<td><pre>
The server's id; empty for a vote, which is keyed by its prop and voter.<br>

json_name: id
go_name: Id</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The kind and the dataset's key: "user/dana".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>outcome</td>
<td><a href="#seed-v1-outcome">seed.v1.Outcome</a></td>
<td><pre>
json_name: outcome
go_name: Outcome</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>start_to_close_timeout</td><td>2 minutes</td></tr>
</table> 

---
<a name="seed-v1-ensurepaper-activity"></a>
### seed.v1.EnsurePaper

<pre>
EnsurePaper finds the paper by which the topic includes the publication,
and creates it, unsigned, only when there is none.
</pre>

**Input:** [seed.v1.EnsurePaperInput](#seed-v1-ensurepaperinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>publication_id</td>
<td>string</td>
<td><pre>
json_name: publicationId
go_name: PublicationId</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>

**Output:** [seed.v1.Ensured](#seed-v1-ensured)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>id</td>
<td>string</td>
<td><pre>
The server's id; empty for a vote, which is keyed by its prop and voter.<br>

json_name: id
go_name: Id</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The kind and the dataset's key: "user/dana".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>outcome</td>
<td><a href="#seed-v1-outcome">seed.v1.Outcome</a></td>
<td><pre>
json_name: outcome
go_name: Outcome</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>start_to_close_timeout</td><td>1 minute</td></tr>
</table> 

---
<a name="seed-v1-ensureprop-activity"></a>
### seed.v1.EnsureProp

<pre>
EnsureProp lists the topic's props and matches type, description and the
author's key id; it creates the prop, signed by the author, only when
none matches.
</pre>

**Input:** [seed.v1.EnsurePropInput](#seed-v1-ensurepropinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>

**Output:** [seed.v1.Ensured](#seed-v1-ensured)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>id</td>
<td>string</td>
<td><pre>
The server's id; empty for a vote, which is keyed by its prop and voter.<br>

json_name: id
go_name: Id</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The kind and the dataset's key: "user/dana".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>outcome</td>
<td><a href="#seed-v1-outcome">seed.v1.Outcome</a></td>
<td><pre>
json_name: outcome
go_name: Outcome</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>start_to_close_timeout</td><td>1 minute</td></tr>
</table> 

---
<a name="seed-v1-setvote-activity"></a>
### seed.v1.SetVote

<pre>
SetVote reads the voter's vote on the prop and sets it, signed by the
voter, only when it is absent or differs.
</pre>

**Input:** [seed.v1.SetVoteInput](#seed-v1-setvoteinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>prop_id</td>
<td>string</td>
<td><pre>
json_name: propId
go_name: PropId</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>

**Output:** [seed.v1.Ensured](#seed-v1-ensured)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>id</td>
<td>string</td>
<td><pre>
The server's id; empty for a vote, which is keyed by its prop and voter.<br>

json_name: id
go_name: Id</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The kind and the dataset's key: "user/dana".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>outcome</td>
<td><a href="#seed-v1-outcome">seed.v1.Outcome</a></td>
<td><pre>
json_name: outcome
go_name: Outcome</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>start_to_close_timeout</td><td>1 minute</td></tr>
</table> 

---
<a name="seed-v1-indexcomparandaresults-activity"></a>
### seed.v1.IndexComparandaResults

<pre>
IndexComparandaResults reads the archive at the key in the worker's
results bucket and names its runs, each top-level folder holding a
manifest.json, and the topic its root's topic.json defines, written as
one entry of a dataset's topics.json. Seed.Invalid when
the worker has no results bucket or topic.json breaks a rule of
topics.json's, Seed.UnknownKey when the bucket holds no such key.
</pre>

**Input:** [seed.v1.IndexComparandaResultsInput](#seed-v1-indexcomparandaresultsinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>key</td>
<td>string</td>
<td><pre>
As ComparandaResults.key.<br>

json_name: key
go_name: Key</pre></td>
</tr>
</table>

**Output:** [seed.v1.ComparandaResultsIndex](#seed-v1-comparandaresultsindex)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>runs</td>
<td>string</td>
<td><pre>
The run folders' names, in the archive's order.<br>

json_name: runs
go_name: Runs</pre></td>
</tr><tr>
<td>topic</td>
<td><a href="#seed-v1-topicentry">seed.v1.TopicEntry</a></td>
<td><pre>
The topic the archive's topic.json defines; unset when it holds none.<br>

json_name: topic
go_name: Topic</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>start_to_close_timeout</td><td>5 minutes</td></tr>
</table> 

---
<a name="seed-v1-checkcomparandarun-activity"></a>
### seed.v1.CheckComparandaRun

<pre>
CheckComparandaRun reads one run of the archive and refuses, before any
write and with no API call, what the API would refuse only partway, and
names the run's papers. Each of the run's papers has a publication
identifier, the DOI, PMID, PMCID or arXiv ID its manifest names or else
the PMID its engine id ends in ("Author_2019_31234567"), each its own, or
the run is Seed.Invalid. A folder the API would refuse only partway, a
body over its cap among it, is Seed.Invalid, as is one that is not a
finished run's, whole. When the input names a files archive, each of the
run's papers must have its PDF there, or the run is Seed.Invalid.
</pre>

**Input:** [seed.v1.ComparandaRunInput](#seed-v1-comparandaruninput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>files</td>
<td>string</td>
<td><pre>
As ComparandaResults.files.<br>

json_name: files
go_name: Files</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
As ComparandaResults.key.<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>name</td>
<td>string</td>
<td><pre>
The run's name; empty for its manifest's, as ComparandaResults.run_names.<br>

json_name: name
go_name: Name</pre></td>
</tr><tr>
<td>run</td>
<td>string</td>
<td><pre>
The run's folder in the archive.<br>

json_name: run
go_name: Run</pre></td>
</tr><tr>
<td>topic</td>
<td>string</td>
<td><pre>
The topic's key: the release's when it defines one, else
ComparandaResults.topic.<br>

json_name: topic
go_name: Topic</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>

**Output:** [seed.v1.ComparandaRunIndex](#seed-v1-comparandarunindex)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>extracted</td>
<td>string</td>
<td><pre>
The papers it extracted, in papers' order.<br>

json_name: extracted
go_name: Extracted</pre></td>
</tr><tr>
<td>papers</td>
<td>string</td>
<td><pre>
Every paper the run was given, then any it holds tables for.<br>

json_name: papers
go_name: Papers</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>heartbeat_timeout</td><td>2 minutes</td></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>schedule_to_close_timeout</td><td>2 minutes</td></tr>
<tr><td>start_to_close_timeout</td><td>10 minutes</td></tr>
</table> 

---
<a name="seed-v1-ensurecomparandapaper-activity"></a>
### seed.v1.EnsureComparandaPaper

<pre>
EnsureComparandaPaper adds the publication of one of the run's papers as
the topic's author and finds or creates the topic's paper including it;
when the input names a files archive, it then finds the publication's
version of record, or creates it, and finds the version's file of the
paper's PDF, or uploads it. A paper the run does not hold is
Seed.Invalid.
</pre>

**Input:** [seed.v1.ComparandaPaperInput](#seed-v1-comparandapaperinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>paper</td>
<td>string</td>
<td><pre>
One of CheckComparandaRun's papers.<br>

json_name: paper
go_name: Paper</pre></td>
</tr><tr>
<td>run</td>
<td><a href="#seed-v1-comparandaruninput">seed.v1.ComparandaRunInput</a></td>
<td><pre>
json_name: run
go_name: Run</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>heartbeat_timeout</td><td>2 minutes</td></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>schedule_to_close_timeout</td><td>2 minutes</td></tr>
<tr><td>start_to_close_timeout</td><td>10 minutes</td></tr>
</table> 

---
<a name="seed-v1-ensurecomparandarun-activity"></a>
### seed.v1.EnsureComparandaRun

<pre>
EnsureComparandaRun finds the run by its name, the input's or else the
folder's, and recorder, Seed.Conflict when that run holds another engine,
roles, pins, frames or papers, each paper's file id among them, than the
load, or creates it, naming the papers and files the input's items
carry; a paper of the run without an id there is Seed.Invalid. It
compares each vocabulary the run holds with the load's: one that differs
is OUTCOME_DIFFERS in a sealed run, and in any other Seed.Conflict before
a vocabulary is added to it. It creates each the run does not hold. Its
warnings are the run's own and those of the papers the run did not
extract.
</pre>

**Input:** [seed.v1.ComparandaRunPapersInput](#seed-v1-comparandarunpapersinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>papers</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
EnsureComparandaPaper's paper and publication-file items.<br>

json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>run</td>
<td><a href="#seed-v1-comparandaruninput">seed.v1.ComparandaRunInput</a></td>
<td><pre>
json_name: run
go_name: Run</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>heartbeat_timeout</td><td>2 minutes</td></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>schedule_to_close_timeout</td><td>2 minutes</td></tr>
<tr><td>start_to_close_timeout</td><td>10 minutes</td></tr>
</table> 

---
<a name="seed-v1-ensurecomparandapaperrecords-activity"></a>
### seed.v1.EnsureComparandaPaperRecords

<pre>
EnsureComparandaPaperRecords records one extracted paper's result and
review set in the run of the input's id, Seed.Invalid when the topic
holds no such run. It compares each the run holds with the load's: one
that differs is OUTCOME_DIFFERS in a sealed run, and in any other
Seed.Conflict before that paper's records are added. It creates each the
run does not hold. What the paper's folder holds that the API takes only
in part loads without it and comes back in the output's warnings.
</pre>

**Input:** [seed.v1.ComparandaPaperRecordsInput](#seed-v1-comparandapaperrecordsinput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>paper</td>
<td>string</td>
<td><pre>
One of CheckComparandaRun's extracted papers.<br>

json_name: paper
go_name: Paper</pre></td>
</tr><tr>
<td>paper_id</td>
<td>string</td>
<td><pre>
json_name: paperId
go_name: PaperId</pre></td>
</tr><tr>
<td>run</td>
<td><a href="#seed-v1-comparandaruninput">seed.v1.ComparandaRunInput</a></td>
<td><pre>
json_name: run
go_name: Run</pre></td>
</tr><tr>
<td>run_id</td>
<td>string</td>
<td><pre>
The run EnsureComparandaRun found or created.<br>

json_name: runId
go_name: RunId</pre></td>
</tr>
</table>

**Output:** [seed.v1.Loaded](#seed-v1-loaded)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>heartbeat_timeout</td><td>2 minutes</td></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>schedule_to_close_timeout</td><td>2 minutes</td></tr>
<tr><td>start_to_close_timeout</td><td>10 minutes</td></tr>
</table> 

---
<a name="seed-v1-sealcomparandarun-activity"></a>
### seed.v1.SealComparandaRun

<pre>
SealComparandaRun seals the run EnsureComparandaRun recorded with its
run-wide review set, which names no paper. In a run not yet sealed it
reads back the results first, Seed.Invalid unless each holds the folder's
rows, then creates the set; in a sealed one it compares the set,
OUTCOME_DIFFERS when it is not the load's, and writes nothing.
</pre>

**Input:** [seed.v1.SealComparandaRunInput](#seed-v1-sealcomparandaruninput)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>papers</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
EnsureComparandaPaper's paper items, "paper/<run>/<engine paper id>".<br>

json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>run</td>
<td><a href="#seed-v1-comparandaruninput">seed.v1.ComparandaRunInput</a></td>
<td><pre>
json_name: run
go_name: Run</pre></td>
</tr><tr>
<td>run_id</td>
<td>string</td>
<td><pre>
As ComparandaPaperRecordsInput.run_id.<br>

json_name: runId
go_name: RunId</pre></td>
</tr>
</table>

**Output:** [seed.v1.Ensured](#seed-v1-ensured)

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>id</td>
<td>string</td>
<td><pre>
The server's id; empty for a vote, which is keyed by its prop and voter.<br>

json_name: id
go_name: Id</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The kind and the dataset's key: "user/dana".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>outcome</td>
<td><a href="#seed-v1-outcome">seed.v1.Outcome</a></td>
<td><pre>
json_name: outcome
go_name: Outcome</pre></td>
</tr>
</table>

**Defaults:**

<table>
<tr><th>Name</th><th>Value</th></tr>
<tr><td>heartbeat_timeout</td><td>2 minutes</td></tr>
<tr><td>retry_policy.max_attempts</td><td>10</td></tr>
<tr><td>retry_policy.max_interval</td><td>1 minute</td></tr>
<tr><td>schedule_to_close_timeout</td><td>2 minutes</td></tr>
<tr><td>start_to_close_timeout</td><td>10 minutes</td></tr>
</table>   

<a name="seed-v1-messages"></a>
## Messages

<a name="seed-v1-comparandapaperinput"></a>
### seed.v1.ComparandaPaperInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>paper</td>
<td>string</td>
<td><pre>
One of CheckComparandaRun's papers.<br>

json_name: paper
go_name: Paper</pre></td>
</tr><tr>
<td>run</td>
<td><a href="#seed-v1-comparandaruninput">seed.v1.ComparandaRunInput</a></td>
<td><pre>
json_name: run
go_name: Run</pre></td>
</tr>
</table>



<a name="seed-v1-comparandapaperrecordsinput"></a>
### seed.v1.ComparandaPaperRecordsInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>paper</td>
<td>string</td>
<td><pre>
One of CheckComparandaRun's extracted papers.<br>

json_name: paper
go_name: Paper</pre></td>
</tr><tr>
<td>paper_id</td>
<td>string</td>
<td><pre>
json_name: paperId
go_name: PaperId</pre></td>
</tr><tr>
<td>run</td>
<td><a href="#seed-v1-comparandaruninput">seed.v1.ComparandaRunInput</a></td>
<td><pre>
json_name: run
go_name: Run</pre></td>
</tr><tr>
<td>run_id</td>
<td>string</td>
<td><pre>
The run EnsureComparandaRun found or created.<br>

json_name: runId
go_name: RunId</pre></td>
</tr>
</table>



<a name="seed-v1-comparandaresults"></a>
### seed.v1.ComparandaResults

<pre>
ComparandaResults names a release archive of Comparanda's runs, by its key
in the worker's results bucket, never its content, and the topic they
belong to.
</pre>

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>files</td>
<td>string</td>
<td><pre>
A zip of the runs' papers' PDFs, by its key in the worker's results
bucket, never its content: "<run folder>/<engine paper id>.pdf", one for
each paper of each run. Each becomes the file of its publication's version
of record. None when empty. A key is never overwritten, as `key`.<br>

json_name: files
go_name: Files</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
A zip of one folder per run, keyed by the release's version. A key names
one release and is never overwritten.<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>run_names</td>
<td><a href="#seed-v1-comparandaresults-runnamesentry">seed.v1.ComparandaResults.RunNamesEntry</a></td>
<td><pre>
Each run's name, the label people know the extraction by, matched to
its folder in the archive. A folder it names is recorded under that
name; any other under its manifest's run_name, else its run_id. A name
the topic's author has not recorded makes a new run, so a reload under a
new name records the folder afresh. A key that names no folder of the
archive is Seed.Invalid before any write.<br>

json_name: runNames
go_name: RunNames</pre></td>
</tr><tr>
<td>topic</td>
<td>string</td>
<td><pre>
The dataset key of the topic, for a release whose archive defines none;
its author records the runs. A topic the load does not write, or one
named beside the release's own, fails the load before any write.<br>

json_name: topic
go_name: Topic</pre></td>
</tr>
</table>



<a name="seed-v1-comparandaresults-runnamesentry"></a>
### seed.v1.ComparandaResults.RunNamesEntry

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>value</td>
<td>string</td>
<td><pre>
json_name: value
go_name: Value</pre></td>
</tr>
</table>



<a name="seed-v1-comparandaresultsindex"></a>
### seed.v1.ComparandaResultsIndex

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>runs</td>
<td>string</td>
<td><pre>
The run folders' names, in the archive's order.<br>

json_name: runs
go_name: Runs</pre></td>
</tr><tr>
<td>topic</td>
<td><a href="#seed-v1-topicentry">seed.v1.TopicEntry</a></td>
<td><pre>
The topic the archive's topic.json defines; unset when it holds none.<br>

json_name: topic
go_name: Topic</pre></td>
</tr>
</table>



<a name="seed-v1-comparandarunindex"></a>
### seed.v1.ComparandaRunIndex

<pre>
ComparandaRunIndex is a run's papers, by their engine ids.
</pre>

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>extracted</td>
<td>string</td>
<td><pre>
The papers it extracted, in papers' order.<br>

json_name: extracted
go_name: Extracted</pre></td>
</tr><tr>
<td>papers</td>
<td>string</td>
<td><pre>
Every paper the run was given, then any it holds tables for.<br>

json_name: papers
go_name: Papers</pre></td>
</tr>
</table>



<a name="seed-v1-comparandaruninput"></a>
### seed.v1.ComparandaRunInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>files</td>
<td>string</td>
<td><pre>
As ComparandaResults.files.<br>

json_name: files
go_name: Files</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
As ComparandaResults.key.<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>name</td>
<td>string</td>
<td><pre>
The run's name; empty for its manifest's, as ComparandaResults.run_names.<br>

json_name: name
go_name: Name</pre></td>
</tr><tr>
<td>run</td>
<td>string</td>
<td><pre>
The run's folder in the archive.<br>

json_name: run
go_name: Run</pre></td>
</tr><tr>
<td>topic</td>
<td>string</td>
<td><pre>
The topic's key: the release's when it defines one, else
ComparandaResults.topic.<br>

json_name: topic
go_name: Topic</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>



<a name="seed-v1-comparandarunpapersinput"></a>
### seed.v1.ComparandaRunPapersInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>papers</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
EnsureComparandaPaper's paper and publication-file items.<br>

json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>run</td>
<td><a href="#seed-v1-comparandaruninput">seed.v1.ComparandaRunInput</a></td>
<td><pre>
json_name: run
go_name: Run</pre></td>
</tr>
</table>



<a name="seed-v1-datasetindex"></a>
### seed.v1.DatasetIndex

<pre>
DatasetIndex is the keys of the records a load writes and the references
between them: a dataset's records less the excluded users and what depends
on them. A key is the dataset's own name for a record, unique within its
kind; the server mints every id.
</pre>

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>excluded</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
One entry per dropped record, in file order: key "<kind>/<key>", no id,
OUTCOME_EXCLUDED.<br>

json_name: excluded
go_name: Excluded</pre></td>
</tr><tr>
<td>papers</td>
<td><a href="#seed-v1-paperentry">seed.v1.PaperEntry</a></td>
<td><pre>
json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>props</td>
<td><a href="#seed-v1-propentry">seed.v1.PropEntry</a></td>
<td><pre>
json_name: props
go_name: Props</pre></td>
</tr><tr>
<td>publications</td>
<td><a href="#seed-v1-publicationentry">seed.v1.PublicationEntry</a></td>
<td><pre>
json_name: publications
go_name: Publications</pre></td>
</tr><tr>
<td>topics</td>
<td>string</td>
<td><pre>
json_name: topics
go_name: Topics</pre></td>
</tr><tr>
<td>users</td>
<td>string</td>
<td><pre>
json_name: users
go_name: Users</pre></td>
</tr><tr>
<td>votes</td>
<td><a href="#seed-v1-voteentry">seed.v1.VoteEntry</a></td>
<td><pre>
json_name: votes
go_name: Votes</pre></td>
</tr>
</table>



<a name="seed-v1-ensureinput"></a>
### seed.v1.EnsureInput

<pre>
EnsureInput names one record of a kind that references nothing the
server has minted.
</pre>

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr>
</table>



<a name="seed-v1-ensurepaperinput"></a>
### seed.v1.EnsurePaperInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>publication_id</td>
<td>string</td>
<td><pre>
json_name: publicationId
go_name: PublicationId</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>



<a name="seed-v1-ensurepropinput"></a>
### seed.v1.EnsurePropInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>



<a name="seed-v1-ensurepublicationinput"></a>
### seed.v1.EnsurePublicationInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>as_user</td>
<td>string</td>
<td><pre>
The dataset key of the user to sign in as.<br>

json_name: asUser
go_name: AsUser</pre></td>
</tr><tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr>
</table>



<a name="seed-v1-ensuretopicinput"></a>
### seed.v1.EnsureTopicInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The topic's key.<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>release</td>
<td>string</td>
<td><pre>
As ComparandaResults.key: when set, the topic is the one the archive's
topic.json defines, and key must be its key.<br>

json_name: release
go_name: Release</pre></td>
</tr>
</table>



<a name="seed-v1-ensured"></a>
### seed.v1.Ensured

<pre>
Ensured is one record after its activity, or dropped from the load.
</pre>

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>id</td>
<td>string</td>
<td><pre>
The server's id; empty for a vote, which is keyed by its prop and voter.<br>

json_name: id
go_name: Id</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The kind and the dataset's key: "user/dana".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>outcome</td>
<td><a href="#seed-v1-outcome">seed.v1.Outcome</a></td>
<td><pre>
json_name: outcome
go_name: Outcome</pre></td>
</tr>
</table>



<a name="seed-v1-environment"></a>
### seed.v1.Environment

<pre>
Environment is the environment a worker serves, injected at its start.
LoadDataset's input asserts it, so a start sent to another environment's
namespace fails before any write.
</pre>

<table>
<tr><th>Value</th><th>Description</th></tr>
<tr>
<td>ENVIRONMENT_UNSPECIFIED</td>
<td></td>
</tr><tr>
<td>ENVIRONMENT_STAGING</td>
<td></td>
</tr><tr>
<td>ENVIRONMENT_PRODUCTION</td>
<td></td>
</tr>
</table>

<a name="seed-v1-indexcomparandaresultsinput"></a>
### seed.v1.IndexComparandaResultsInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>key</td>
<td>string</td>
<td><pre>
As ComparandaResults.key.<br>

json_name: key
go_name: Key</pre></td>
</tr>
</table>



<a name="seed-v1-indexdatasetinput"></a>
### seed.v1.IndexDatasetInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>exclude_users</td>
<td>string</td>
<td><pre>
As LoadDatasetInput.exclude_users.<br>

json_name: excludeUsers
go_name: ExcludeUsers</pre></td>
</tr>
</table>



<a name="seed-v1-loadcomparandaresultsinput"></a>
### seed.v1.LoadComparandaResultsInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>index</td>
<td><a href="#seed-v1-comparandaresultsindex">seed.v1.ComparandaResultsIndex</a></td>
<td><pre>
IndexComparandaResults' output, read before the load's first write.<br>

json_name: index
go_name: Index</pre></td>
</tr><tr>
<td>results</td>
<td><a href="#seed-v1-comparandaresults">seed.v1.ComparandaResults</a></td>
<td><pre>
json_name: results
go_name: Results</pre></td>
</tr><tr>
<td>topics</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
LoadTopics' output, which resolves the topic.<br>

json_name: topics
go_name: Topics</pre></td>
</tr>
</table>



<a name="seed-v1-loaddatasetinput"></a>
### seed.v1.LoadDatasetInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
A directory of the worker's datasets, datasets/<dataset>/.<br>

json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>environment</td>
<td><a href="#seed-v1-environment">seed.v1.Environment</a></td>
<td><pre>
json_name: environment
go_name: Environment</pre></td>
</tr><tr>
<td>exclude_users</td>
<td>string</td>
<td><pre>
The dataset keys of the users a review rejected. The load drops each, and
every record that is or depends on one: their topics, papers, props and
votes, what is on a dropped topic, and a publication only dropped papers
include. A key that is not one of the dataset's users fails the load.<br>

json_name: excludeUsers
go_name: ExcludeUsers</pre></td>
</tr><tr>
<td>results</td>
<td><a href="#seed-v1-comparandaresults">seed.v1.ComparandaResults</a></td>
<td><pre>
Comparanda's results to load after the dataset; none when unset.<br>

json_name: results
go_name: Results</pre></td>
</tr>
</table>



<a name="seed-v1-loaddatasetoutput"></a>
### seed.v1.LoadDatasetOutput

<pre>
LoadDatasetOutput reports each kind's records, so a second run reads as
all OUTCOME_FOUND, but for a run's records that differ.
</pre>

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>excluded</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
The records the load dropped, each OUTCOME_EXCLUDED with no id.<br>

json_name: excluded
go_name: Excluded</pre></td>
</tr><tr>
<td>papers</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
Publications and papers.<br>

json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>props</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
Props and votes.<br>

json_name: props
go_name: Props</pre></td>
</tr><tr>
<td>results</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
As LoadComparandaResults' output.<br>

json_name: results
go_name: Results</pre></td>
</tr><tr>
<td>topics</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
The dataset's topics, then the release's when it defines one.<br>

json_name: topics
go_name: Topics</pre></td>
</tr><tr>
<td>users</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
json_name: users
go_name: Users</pre></td>
</tr>
</table>



<a name="seed-v1-loadpropsandvotesinput"></a>
### seed.v1.LoadPropsAndVotesInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>props</td>
<td><a href="#seed-v1-propentry">seed.v1.PropEntry</a></td>
<td><pre>
json_name: props
go_name: Props</pre></td>
</tr><tr>
<td>topics</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
json_name: topics
go_name: Topics</pre></td>
</tr><tr>
<td>votes</td>
<td><a href="#seed-v1-voteentry">seed.v1.VoteEntry</a></td>
<td><pre>
json_name: votes
go_name: Votes</pre></td>
</tr>
</table>



<a name="seed-v1-loadpublicationsandpapersinput"></a>
### seed.v1.LoadPublicationsAndPapersInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>papers</td>
<td><a href="#seed-v1-paperentry">seed.v1.PaperEntry</a></td>
<td><pre>
json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>publications</td>
<td><a href="#seed-v1-publicationentry">seed.v1.PublicationEntry</a></td>
<td><pre>
json_name: publications
go_name: Publications</pre></td>
</tr><tr>
<td>topics</td>
<td><a href="#seed-v1-loaded">seed.v1.Loaded</a></td>
<td><pre>
LoadTopics' output, which resolves each paper's topic.<br>

json_name: topics
go_name: Topics</pre></td>
</tr>
</table>



<a name="seed-v1-loadtopicsinput"></a>
### seed.v1.LoadTopicsInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>topics</td>
<td>string</td>
<td><pre>
json_name: topics
go_name: Topics</pre></td>
</tr>
</table>



<a name="seed-v1-loadusersinput"></a>
### seed.v1.LoadUsersInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>users</td>
<td>string</td>
<td><pre>
json_name: users
go_name: Users</pre></td>
</tr>
</table>



<a name="seed-v1-loaded"></a>
### seed.v1.Loaded

<pre>
Loaded is what a child did, one entry per record, in the order it wrote
them.
</pre>

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>items</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
json_name: items
go_name: Items</pre></td>
</tr><tr>
<td>warnings</td>
<td><a href="#seed-v1-warning">seed.v1.Warning</a></td>
<td><pre>
json_name: warnings
go_name: Warnings</pre></td>
</tr>
</table>



<a name="seed-v1-outcome"></a>
### seed.v1.Outcome

<pre>
Outcome is what an activity did to one record.
</pre>

<table>
<tr><th>Value</th><th>Description</th></tr>
<tr>
<td>OUTCOME_UNSPECIFIED</td>
<td></td>
</tr><tr>
<td>OUTCOME_CREATED</td>
<td><pre>
It wrote the record.
</pre></td>
</tr><tr>
<td>OUTCOME_FOUND</td>
<td><pre>
The record was already there as the dataset holds it; nothing written.
</pre></td>
</tr><tr>
<td>OUTCOME_UPDATED</td>
<td><pre>
An upserted record differed and was written again.
</pre></td>
</tr><tr>
<td>OUTCOME_EXCLUDED</td>
<td><pre>
The load dropped the record because it is, or depends on, an excluded
member; nothing written by this load.
</pre></td>
</tr><tr>
<td>OUTCOME_DIFFERS</td>
<td><pre>
The record is written once, and the one there differs from the load's;
nothing written.
</pre></td>
</tr>
</table>

<a name="seed-v1-paperentry"></a>
### seed.v1.PaperEntry

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>publication</td>
<td>string</td>
<td><pre>
json_name: publication
go_name: Publication</pre></td>
</tr><tr>
<td>topic</td>
<td>string</td>
<td><pre>
json_name: topic
go_name: Topic</pre></td>
</tr>
</table>



<a name="seed-v1-propentry"></a>
### seed.v1.PropEntry

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>topic</td>
<td>string</td>
<td><pre>
json_name: topic
go_name: Topic</pre></td>
</tr>
</table>



<a name="seed-v1-publicationentry"></a>
### seed.v1.PublicationEntry

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>as_user</td>
<td>string</td>
<td><pre>
The user whose session the unsigned create is sent with: the author of
the first kept paper that includes it.<br>

json_name: asUser
go_name: AsUser</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr>
</table>



<a name="seed-v1-sealcomparandaruninput"></a>
### seed.v1.SealComparandaRunInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>papers</td>
<td><a href="#seed-v1-ensured">seed.v1.Ensured</a></td>
<td><pre>
EnsureComparandaPaper's paper items, "paper/<run>/<engine paper id>".<br>

json_name: papers
go_name: Papers</pre></td>
</tr><tr>
<td>run</td>
<td><a href="#seed-v1-comparandaruninput">seed.v1.ComparandaRunInput</a></td>
<td><pre>
json_name: run
go_name: Run</pre></td>
</tr><tr>
<td>run_id</td>
<td>string</td>
<td><pre>
As ComparandaPaperRecordsInput.run_id.<br>

json_name: runId
go_name: RunId</pre></td>
</tr>
</table>



<a name="seed-v1-setvoteinput"></a>
### seed.v1.SetVoteInput

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>dataset</td>
<td>string</td>
<td><pre>
json_name: dataset
go_name: Dataset</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>prop_id</td>
<td>string</td>
<td><pre>
json_name: propId
go_name: PropId</pre></td>
</tr><tr>
<td>topic_id</td>
<td>string</td>
<td><pre>
json_name: topicId
go_name: TopicId</pre></td>
</tr>
</table>



<a name="seed-v1-topicentry"></a>
### seed.v1.TopicEntry

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>author</td>
<td>string</td>
<td><pre>
The dataset key of the user who creates it.<br>

json_name: author
go_name: Author</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr>
</table>



<a name="seed-v1-voteentry"></a>
### seed.v1.VoteEntry

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>key</td>
<td>string</td>
<td><pre>
json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>prop</td>
<td>string</td>
<td><pre>
json_name: prop
go_name: Prop</pre></td>
</tr><tr>
<td>topic</td>
<td>string</td>
<td><pre>
json_name: topic
go_name: Topic</pre></td>
</tr>
</table>



<a name="seed-v1-warning"></a>
### seed.v1.Warning

<pre>
Warning is one thing a run folder holds that its records cannot carry, and
how many times. One cause may count under several, so counts do not add up.
</pre>

<table>
<tr>
<th>Attribute</th>
<th>Type</th>
<th>Description</th>
</tr>
<tr>
<td>count</td>
<td>uint32</td>
<td><pre>
json_name: count
go_name: Count</pre></td>
</tr><tr>
<td>key</td>
<td>string</td>
<td><pre>
The dataset key of the run, or of the run's paper: "run-1" or
"run-1/author_2019_31234567".<br>

json_name: key
go_name: Key</pre></td>
</tr><tr>
<td>what</td>
<td>string</td>
<td><pre>
What happened.<br>

json_name: what
go_name: What</pre></td>
</tr>
</table>

