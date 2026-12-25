package repository

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"github.com/jozala/omnigrex/internal/collaboration"
	"github.com/jozala/omnigrex/internal/runtime/execution"
)

// Changes tells listeners which Work Items were written to, whoever wrote: a
// person, a webhook, a worker, or a timer. Every binding hands out its ports
// through Announcing, so no write of a port goes unannounced and no caller has to
// remember it (decision 0111).
type Changes struct {
	mutex     sync.Mutex
	listeners []func(workItem string, saved *WorkItem)
}

// Listen calls listener for as long as changes live, after each write to a Work Item
// was stored: with its ID and, when the write saved the Work Item itself, with that as
// it is stored now, which listener only reads. The writer waits for listener. A
// write whose outcome is unknown is told, too, and one that found nothing to change
// may be, but none that these ports refused. Without changes, nothing is told.
func (changes *Changes) Listen(listener func(workItem string, saved *WorkItem)) {
	if changes == nil {
		return
	}
	changes.mutex.Lock()
	defer changes.mutex.Unlock()
	changes.listeners = append(changes.listeners, listener)
}

func (changes *Changes) tell(workItem string, saved *WorkItem) {
	changes.mutex.Lock()
	listeners := slices.Clone(changes.listeners)
	changes.mutex.Unlock()
	for _, listener := range listeners {
		listener(workItem, saved)
	}
}

// wrote tells of the write to workItem that returned err.
func (changes *Changes) wrote(workItem string, err error) {
	if !refused(err) {
		changes.tell(workItem, nil)
	}
}

// saved tells of the write that returned item and err for the Work Item of ID
// workItem.
func (changes *Changes) saved(workItem string, item WorkItem, err error) {
	if err != nil {
		changes.wrote(workItem, err)
		return
	}
	changes.tell(item.ID, &item)
}

// refused reports whether err tells that a write stored nothing. After any other
// failure nobody knows.
func refused(err error) bool {
	return slices.ContainsFunc([]error{ErrNotFound, ErrExists, ErrStale, ErrInvalid, ErrStartLimit, execution.ErrAuthorityLost}, func(refusal error) bool {
		return errors.Is(err, refusal)
	})
}

// Announcing returns repositories whose writes to a Work Item changes tells, each
// once it was stored.
func Announcing(repositories Repositories, changes *Changes) Repositories {
	repositories.Changes = changes
	repositories.WorkItems = announcedWorkItems{repositories.WorkItems, changes}
	repositories.Collaboration = announcedCollaboration{repositories.Collaboration, changes}
	repositories.Conversation = announcedConversation{repositories.Conversation, changes}
	repositories.Mirroring = announcedMirroring{repositories.Mirroring, changes}
	repositories.ModelCalls = announcedModelCalls{repositories.ModelCalls, changes}
	repositories.Installed = announcedInstalled{repositories.Installed, changes}
	return repositories
}

// The types below replace the writes of their port, and pass on its reads.
// TestEveryWriteIsAnnounced fails for a method of a port that is neither announced nor
// known there as one that changes nothing of a Work Item.

type announcedWorkItems struct {
	WorkItems
	changes *Changes
}

func (items announcedWorkItems) Create(ctx context.Context, item WorkItem) (WorkItem, error) {
	created, err := items.WorkItems.Create(ctx, item)
	items.changes.saved(item.ID, created, err)
	return created, err
}

func (items announcedWorkItems) CreateFrom(ctx context.Context, creation Creation) (WorkItem, bool, error) {
	item, created, err := items.WorkItems.CreateFrom(ctx, creation)
	if created || err != nil {
		items.changes.saved(creation.Item.ID, item, err)
		items.changes.wrote(creation.Source, err)
	}
	return item, created, err
}

func (items announcedWorkItems) Save(ctx context.Context, item WorkItem) (WorkItem, error) {
	saved, err := items.WorkItems.Save(ctx, item)
	items.changes.saved(item.ID, saved, err)
	return saved, err
}

func (items announcedWorkItems) SaveFenced(ctx context.Context, item WorkItem, fence execution.AuthorityFence) (WorkItem, error) {
	saved, err := items.WorkItems.SaveFenced(ctx, item, fence)
	items.changes.saved(item.ID, saved, err)
	return saved, err
}

type announcedConversation struct {
	Conversation
	changes *Changes
}

func (conversation announcedConversation) Record(ctx context.Context, workItem string, entry Entry) (Entry, error) {
	stored, err := conversation.Conversation.Record(ctx, workItem, entry)
	conversation.changes.wrote(workItem, err)
	return stored, err
}

type announcedMirroring struct {
	Mirroring
	changes *Changes
}

func (mirroring announcedMirroring) Save(ctx context.Context, stored, next MirrorJob) error {
	err := mirroring.Mirroring.Save(ctx, stored, next)
	mirroring.changes.wrote(stored.WorkItem, err)
	return err
}

type announcedModelCalls struct {
	ModelCalls
	changes *Changes
}

func (calls announcedModelCalls) Record(ctx context.Context, call ModelCall) error {
	err := calls.ModelCalls.Record(ctx, call)
	calls.changes.wrote(call.WorkItem, err)
	return err
}

type announcedInstalled struct {
	InstalledRepositories
	changes *Changes
}

func (installed announcedInstalled) Replace(ctx context.Context, repositories []CodeRepository) ([]string, error) {
	affected, err := installed.InstalledRepositories.Replace(ctx, repositories)
	for _, workItem := range affected {
		installed.changes.wrote(workItem, err)
	}
	return affected, err
}

type announcedCollaboration struct {
	Collaboration
	changes *Changes
}

func (collaborations announcedCollaboration) Open(ctx context.Context, workItem string, channel CollaborationChannel) error {
	err := collaborations.Collaboration.Open(ctx, workItem, channel)
	collaborations.changes.wrote(workItem, err)
	return err
}

func (collaborations announcedCollaboration) AdmitHumanInput(ctx context.Context, input collaboration.HumanInput) (collaboration.Receipt, error) {
	receipt, err := collaborations.Collaboration.AdmitHumanInput(ctx, input)
	collaborations.changes.wrote(input.WorkItemID, err)
	return receipt, err
}

func (collaborations announcedCollaboration) ReserveCollaborationReceipt(ctx context.Context, workItem, receipt string, artifact collaboration.RenderedPublication) (collaboration.RenderedPublication, uint64, error) {
	reserved, attempt, err := collaborations.Collaboration.ReserveCollaborationReceipt(ctx, workItem, receipt, artifact)
	collaborations.changes.wrote(workItem, err)
	return reserved, attempt, err
}

func (collaborations announcedCollaboration) RejectCollaborationReceipt(ctx context.Context, workItem, receipt string, attempt uint64) error {
	err := collaborations.Collaboration.RejectCollaborationReceipt(ctx, workItem, receipt, attempt)
	collaborations.changes.wrote(workItem, err)
	return err
}

func (collaborations announcedCollaboration) Retire(ctx context.Context, workItem string) error {
	err := collaborations.Collaboration.Retire(ctx, workItem)
	collaborations.changes.wrote(workItem, err)
	return err
}

func (collaborations announcedCollaboration) Prepare(ctx context.Context, workItem, participant, turn string, lineage ...string) (map[string]json.RawMessage, error) {
	projection, err := collaborations.Collaboration.Prepare(ctx, workItem, participant, turn, lineage...)
	collaborations.changes.wrote(workItem, err)
	return projection, err
}

func (collaborations announcedCollaboration) Request(ctx context.Context, fence execution.AuthorityFence, workItem, operation, introduction string, questions []collaboration.Question, preflight func(collaboration.Round) error) (collaboration.Round, error) {
	round, err := collaborations.Collaboration.Request(ctx, fence, workItem, operation, introduction, questions, preflight)
	collaborations.changes.wrote(workItem, err)
	return round, err
}

func (collaborations announcedCollaboration) ConfirmPublication(ctx context.Context, workItem, round string, source collaboration.Source) error {
	err := collaborations.Collaboration.ConfirmPublication(ctx, workItem, round, source)
	collaborations.changes.wrote(workItem, err)
	return err
}

func (collaborations announcedCollaboration) Resolve(ctx context.Context, fence execution.AuthorityFence, workItem, operation, round string, resolutions []collaboration.Resolution) error {
	err := collaborations.Collaboration.Resolve(ctx, fence, workItem, operation, round, resolutions)
	collaborations.changes.wrote(workItem, err)
	return err
}

func (collaborations announcedCollaboration) Assess(ctx context.Context, fence execution.AuthorityFence, workItem, operation string, assessments []collaboration.Assessment) error {
	err := collaborations.Collaboration.Assess(ctx, fence, workItem, operation, assessments)
	collaborations.changes.wrote(workItem, err)
	return err
}

func (collaborations announcedCollaboration) ReconcileClarificationNonPublication(ctx context.Context, workItem, turn, operation string) (bool, error) {
	reconciled, err := collaborations.Collaboration.ReconcileClarificationNonPublication(ctx, workItem, turn, operation)
	collaborations.changes.wrote(workItem, err)
	return reconciled, err
}
