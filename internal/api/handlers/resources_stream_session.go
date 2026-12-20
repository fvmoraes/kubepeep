package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fvmoraes/ginger/pkg/sse"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/fvmoraes/kubepeep/internal/services/namespaces"
	resourcecore "github.com/fvmoraes/kubepeep/internal/services/resources"
)

const defaultResourceReplayRetention = 30 * time.Second
const defaultStreamReauthorizationInterval = 60 * time.Second

const (
	// Snapshot delivery yields to the bounded consumers instead of bursting
	// into their queues: pending bytes above the watermark pause the
	// deliverer until the reader drains, so a slow reader keeps receiving
	// steady progress and the whole transactional snapshot instead of a
	// slow_consumer reset (incident PH2-LIVE-RESET, face one). The client
	// queue limits themselves stay unchanged. The deliverer runs off the
	// session loop on purpose: the loop must keep draining the watch
	// subscriptions, otherwise the manager-side queues overflow and reset
	// the stream from upstream.
	snapshotDrainWatermarkBytes = 256 << 10
	snapshotPaceStep            = 5 * time.Millisecond
	// Per-wait budget that only expires when a consumer makes no progress at
	// all; any drained byte extends it. A consumer that never drains still
	// reaches its documented slow_consumer terminal in bounded time (face
	// two); a real reader never waits the full budget.
	defaultSnapshotPaceBudget = 500 * time.Millisecond
	maxSnapshotDeliveryWait   = 60 * time.Second
)

type resourceStreamSource struct {
	topic        resourcecore.Topic
	key          string
	namespace    string
	subscription *resourcecore.Subscription
}

type resourceStreamIncoming struct {
	source resourceStreamSource
	event  resourcecore.StreamEvent
	err    error
}

type resourceStreamSession struct {
	handler    *ResourceStreams
	service    ResourceStreamService
	binding    namespaces.SelectionBinding
	resolution namespaces.ScopeResolution
	// A globally authorized watch for an explicit scope must never publish
	// objects outside the requested namespaces to any replay client.
	allowedNamespaces       map[string]struct{}
	requestedNamespaceCount int
	topics                  []resourcecore.Topic
	streamID                string
	ring                    *resourcecore.ReplayRing
	sources                 []resourceStreamSource

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once

	mu          sync.Mutex
	clients     map[*resourceReplayClient]struct{}
	terminal    *resourcecore.StreamEvent
	snapshotIDs map[resourcecore.Topic]string
	idleTimer   *time.Timer
	expired     bool
	createdAt   time.Time
	// deliveryDone receives the topic once its async snapshot delivery
	// finished; the session loop then flushes the deltas buffered while the
	// paced delivery was in flight.
	deliveryDone chan resourcecore.Topic
}

type resourceReplayClient struct {
	mu     sync.Mutex
	signal chan struct{}
	queue  []resourceReplayDelivery
	bytes  int
	closed bool
}

type resourceReplayDelivery struct {
	entry    resourcecore.ReplayEntry
	terminal bool
	bytes    int
}

func (handler *ResourceStreams) createStreamSession(binding namespaces.SelectionBinding, resolution, requested namespaces.ScopeResolution, topics []resourcecore.Topic) (*resourceStreamSession, error) {
	ring, err := resourcecore.NewReplayRing(handler.instance, binding.Generation, topics)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	session := &resourceStreamSession{
		handler: handler, service: handler.service, binding: binding, resolution: resolution,
		requestedNamespaceCount: len(requested.Namespaces),
		topics:                  append([]resourcecore.Topic(nil), topics...), streamID: randomOpaque("str_"), ring: ring,
		ctx: ctx, cancel: cancel, clients: map[*resourceReplayClient]struct{}{}, snapshotIDs: map[resourcecore.Topic]string{}, createdAt: handler.now().UTC(),
		deliveryDone: make(chan resourcecore.Topic, len(topics)),
	}
	if resolution.PreferGlobal && !requested.PreferGlobal {
		session.allowedNamespaces = make(map[string]struct{}, len(requested.Namespaces))
		for _, namespace := range requested.Namespaces {
			session.allowedNamespaces[namespace] = struct{}{}
		}
	}
	for _, topic := range topics {
		session.snapshotIDs[topic] = randomOpaque("snap_")
		for _, gvr := range resourcecore.TopicGVRs(topic) {
			for _, namespace := range resolution.Namespaces {
				subscription, subscribeErr := handler.service.Subscribe(ctx, binding, resolution, topic, gvr, namespace)
				if subscribeErr != nil {
					session.stop()
					return nil, subscribeErr
				}
				session.sources = append(session.sources, resourceStreamSource{topic: topic, key: streamSourceKey(topic, gvr, namespace), namespace: namespace, subscription: subscription})
			}
		}
	}
	if err = handler.registerStreamSession(session); err != nil {
		session.stop()
		return nil, err
	}
	return session, nil
}

func (handler *ResourceStreams) registerStreamSession(session *resourceStreamSession) error {
	var evicted *resourceStreamSession
	handler.streamMu.Lock()
	if handler.streamSessions == nil {
		handler.streamSessions = map[string]*resourceStreamSession{}
	}
	if len(handler.streamSessions) >= resourcecore.MaximumStreams {
		for _, candidate := range handler.streamSessions {
			candidate.mu.Lock()
			idle := len(candidate.clients) == 0
			candidate.mu.Unlock()
			if idle && (evicted == nil || candidate.createdAt.Before(evicted.createdAt)) {
				evicted = candidate
			}
		}
		if evicted == nil {
			handler.streamMu.Unlock()
			return &resourcecore.DomainError{Code: resourcecore.CodeLimitExceeded, Message: "The stream replay limit was reached."}
		}
		delete(handler.streamSessions, evicted.ring.Epoch())
	}
	handler.streamSessions[session.ring.Epoch()] = session
	handler.streamMu.Unlock()
	if evicted != nil {
		evicted.expire()
	}
	return nil
}

func streamSourceKey(topic resourcecore.Topic, gvr schema.GroupVersionResource, namespace string) string {
	return string(topic) + "\x00" + gvr.String() + "\x00" + namespace
}

func (handler *ResourceStreams) resumableSession(lastID string) *resourceStreamSession {
	parts := strings.Split(lastID, ".")
	if len(parts) != 3 {
		return nil
	}
	handler.streamMu.Lock()
	session := handler.streamSessions[parts[1]]
	handler.streamMu.Unlock()
	return session
}

func (handler *ResourceStreams) removeStreamSession(epoch string, expected *resourceStreamSession) {
	handler.streamMu.Lock()
	if handler.streamSessions[epoch] == expected {
		delete(handler.streamSessions, epoch)
	}
	handler.streamMu.Unlock()
}

func (session *resourceStreamSession) start() { go session.run() }

func (session *resourceStreamSession) attach(lastID, expectedBinding string) (*resourceReplayClient, []resourcecore.ReplayEntry, error) {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.expired {
		return nil, nil, resourcecore.ErrResumeUnavailable
	}
	var replay []resourcecore.ReplayEntry
	var err error
	if lastID != "" {
		replay, err = session.ring.ReplayEntries(lastID, expectedBinding)
		if err != nil {
			return nil, nil, err
		}
	}
	if session.idleTimer != nil {
		session.idleTimer.Stop()
		session.idleTimer = nil
	}
	client := newResourceReplayClient()
	session.clients[client] = struct{}{}
	if session.terminal != nil {
		client.forceTerminal(*session.terminal)
	}
	return client, replay, nil
}

func (session *resourceStreamSession) detach(client *resourceReplayClient) {
	if client == nil {
		return
	}
	client.close()
	session.mu.Lock()
	delete(session.clients, client)
	if len(session.clients) == 0 && !session.expired {
		retention := session.handler.replayRetention
		if retention <= 0 {
			retention = defaultResourceReplayRetention
		}
		if session.idleTimer != nil {
			session.idleTimer.Stop()
		}
		session.idleTimer = time.AfterFunc(retention, session.expire)
	}
	session.mu.Unlock()
}

func (session *resourceStreamSession) expire() {
	session.mu.Lock()
	if len(session.clients) != 0 || session.expired {
		session.mu.Unlock()
		return
	}
	session.expired = true
	session.mu.Unlock()
	session.stop()
	session.handler.removeStreamSession(session.ring.Epoch(), session)
}

func (session *resourceStreamSession) stop() {
	session.once.Do(func() {
		session.cancel()
		for _, source := range session.sources {
			if source.subscription != nil {
				source.subscription.Close()
			}
		}
	})
}

func (session *resourceStreamSession) filterScopedEvent(event resourcecore.StreamEvent) (resourcecore.StreamEvent, bool) {
	if session.allowedNamespaces == nil {
		return event, true
	}
	if event.Object != nil {
		if _, allowed := session.allowedNamespaces[topicObjectNamespace(event.Object)]; !allowed {
			return event, false
		}
	}
	if event.Deleted != nil {
		if _, allowed := session.allowedNamespaces[event.Deleted.Namespace]; !allowed {
			return event, false
		}
	}
	if event.Event == "added" || event.Event == "modified" {
		if event.Object == nil {
			return event, false
		}
	}
	if event.Event == "deleted" && event.Deleted == nil {
		return event, false
	}
	if len(event.Items) > 0 {
		filtered := make([]resourcecore.TopicObject, 0, len(event.Items))
		for _, item := range event.Items {
			if _, allowed := session.allowedNamespaces[topicObjectNamespace(item)]; allowed {
				filtered = append(filtered, item)
			}
		}
		event.Items = filtered
	}
	return event, true
}

func topicObjectNamespace(object resourcecore.TopicObject) string {
	switch item := object.(type) {
	case resourcecore.PodDTO:
		return item.Namespace
	case resourcecore.EventDTO:
		return item.Namespace
	case resourcecore.WorkloadDTO:
		return item.Namespace
	case resourcecore.ServiceDTO:
		return item.Namespace
	case resourcecore.IngressDTO:
		return item.Namespace
	case resourcecore.EndpointSliceDTO:
		return item.Namespace
	case resourcecore.ConfigMapListDTO:
		return item.Namespace
	default:
		return ""
	}
}

func (session *resourceStreamSession) publish(event resourcecore.StreamEvent) bool {
	if event.Generation == "" {
		event.Generation = session.binding.Generation
	}
	if event.ObservedAt == "" && event.Event != "reset" && event.Event != "error" {
		event.ObservedAt = session.handler.now().UTC().Format(time.RFC3339Nano)
	}
	if event.Event == "reset" || event.Event == "error" {
		session.publishTerminal(event)
		return false
	}
	session.mu.Lock()
	if session.expired || session.terminal != nil {
		session.mu.Unlock()
		return false
	}
	id, err := session.ring.Append(event)
	if err != nil {
		session.mu.Unlock()
		session.publishTerminal(resourcecore.StreamEvent{Event: "reset", Topic: event.Topic, Generation: session.binding.Generation, Reason: "event_too_large", RefetchRequired: true})
		return false
	}
	entry := resourcecore.ReplayEntry{ID: id, Event: event}
	for client := range session.clients {
		if !client.push(entry) {
			client.forceTerminal(resourcecore.StreamEvent{Event: "reset", Topic: event.Topic, Generation: session.binding.Generation, Reason: "slow_consumer", RefetchRequired: true})
			delete(session.clients, client)
		}
	}
	session.mu.Unlock()
	return true
}

// Progress is a bounded, non-authoritative preview. It is intentionally not
// replayed: reconnects receive the transactional snapshot once it is ready.
func (session *resourceStreamSession) publishTransient(event resourcecore.StreamEvent) bool {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.expired || session.terminal != nil {
		return false
	}
	entry := resourcecore.ReplayEntry{Event: event}
	for client := range session.clients {
		if !client.push(entry) {
			client.forceTerminal(resourcecore.StreamEvent{Event: "reset", Topic: event.Topic, Generation: session.binding.Generation, Reason: "slow_consumer", RefetchRequired: true})
			delete(session.clients, client)
		}
	}
	return true
}

func (session *resourceStreamSession) publishTerminal(event resourcecore.StreamEvent) {
	if event.Generation == "" {
		event.Generation = session.binding.Generation
	}
	session.mu.Lock()
	if session.expired || session.terminal != nil {
		session.mu.Unlock()
		return
	}
	terminal := event
	session.terminal = &terminal
	for client := range session.clients {
		client.pushTerminal(event)
	}
	session.mu.Unlock()
	session.stop()
}

func (session *resourceStreamSession) run() {
	incoming := make(chan resourceStreamIncoming, min(resourcecore.MaximumStreamQueueEvents, max(1, len(session.sources)*8)))
	// Snapshot deliveries finish off the session loop; this channel carries
	// the completion signal so the loop can flush the deltas buffered while
	// the paced delivery was in flight.
	deliveryDone := make(chan resourcecore.Topic, len(session.topics))
	for _, source := range session.sources {
		source := source
		go func() {
			for {
				event, err := source.subscription.Next(session.ctx)
				select {
				case incoming <- resourceStreamIncoming{source: source, event: event, err: err}:
				case <-session.ctx.Done():
					return
				}
				if err != nil {
					return
				}
			}
		}()
	}
	interval := session.handler.reauthorizeEvery
	if interval <= 0 {
		interval = defaultStreamReauthorizationInterval
	}
	reauthorize := time.NewTicker(interval)
	defer reauthorize.Stop()
	expected := map[resourcecore.Topic]int{}
	for _, source := range session.sources {
		expected[source.topic]++
	}
	states := map[resourcecore.Topic]*resourceTopicSnapshot{}
	for _, topic := range session.topics {
		states[topic] = &resourceTopicSnapshot{expected: expected[topic], items: []resourcecore.TopicObject{}, finalSources: map[string]struct{}{}, finalNamespaces: map[string]int{}, buffered: []resourcecore.StreamEvent{}}
	}
	for {
		select {
		case <-session.ctx.Done():
			return
		case topic := <-deliveryDone:
			state := states[topic]
			if state == nil {
				continue
			}
			session.mu.Lock()
			state.delivering = false
			buffered := state.buffered
			state.buffered = nil
			state.bufferedBytes = 0
			session.mu.Unlock()
			for _, event := range buffered {
				if !session.publish(event) {
					return
				}
			}
		case <-reauthorize.C:
			if err := session.service.ReauthorizeTopics(session.ctx, session.binding, session.resolution, session.topics); err != nil {
				session.publishTerminal(resourcecore.StreamEvent{Event: "error", Topic: session.topics[0], Generation: session.binding.Generation, Reason: string(resourcecore.ErrorCodeOf(err)), RefetchRequired: true})
				return
			}
		case item := <-incoming:
			if item.err != nil {
				if errors.Is(item.err, context.Canceled) || errors.Is(item.err, io.EOF) && session.ctx.Err() != nil {
					return
				}
				session.publishTerminal(resourcecore.StreamEvent{Event: "error", Topic: item.source.topic, Generation: session.binding.Generation, Reason: string(resourcecore.CodeClusterUnavailable), RefetchRequired: true})
				return
			}
			event, allowed := session.filterScopedEvent(item.event)
			if !allowed {
				continue
			}
			if event.Event == "reset" || event.Event == "error" {
				session.publishTerminal(event)
				return
			}
			state := states[item.source.topic]
			if state == nil {
				session.publishTerminal(resourcecore.StreamEvent{Event: "reset", Topic: item.source.topic, Generation: session.binding.Generation, Reason: "event_too_large", RefetchRequired: true})
				return
			}
			if !state.complete {
				if event.Event == "progress" {
					preview := event.Items
					if remaining := 500 - state.previewSent; len(preview) > remaining {
						preview = preview[:max(0, remaining)]
					}
					state.previewSent += len(preview)
					if len(preview) > 0 && !session.publishTransient(resourcecore.StreamEvent{
						Event: "progress", Topic: item.source.topic, Generation: session.binding.Generation,
						Items: preview, CompletedNamespaces: len(state.finalNamespaces), RequestedNamespaces: session.requestedNamespaceCount,
					}) {
						return
					}
					continue
				}
				if event.Event == "snapshot" {
					if _, alreadyFinal := state.finalSources[item.source.key]; alreadyFinal {
						session.publishTerminal(resourcecore.StreamEvent{Event: "reset", Topic: item.source.topic, Generation: session.binding.Generation, Reason: "snapshot_too_large", RefetchRequired: true})
						return
					}
					if !state.addItems(event.Items) {
						session.publishTerminal(resourcecore.StreamEvent{Event: "reset", Topic: item.source.topic, Generation: session.binding.Generation, Reason: "snapshot_too_large", RefetchRequired: true})
						return
					}
					if state.expected == 1 {
						state.resourceVersion = event.ResourceVersion
					}
					if event.Final {
						state.finalSources[item.source.key] = struct{}{}
						state.finalNamespaces[item.source.namespace]++
					}
					completedNamespaces := 0
					for _, count := range state.finalNamespaces {
						if count == len(resourcecore.TopicGVRs(item.source.topic)) {
							completedNamespaces++
						}
					}
					if session.resolution.PreferGlobal && event.Final && state.expected == 1 {
						completedNamespaces = session.requestedNamespaceCount
					}
					preview := event.Items
					if remaining := 500 - state.previewSent; len(preview) > remaining {
						preview = preview[:max(0, remaining)]
					}
					state.previewSent += len(preview)
					if (len(preview) > 0 || event.Final) && !session.publishTransient(resourcecore.StreamEvent{
						Event: "progress", Topic: item.source.topic, Generation: session.binding.Generation,
						Items: preview, CompletedNamespaces: completedNamespaces, RequestedNamespaces: session.requestedNamespaceCount,
					}) {
						return
					}
					if len(state.finalSources) == state.expected {
						chunks, err := resourcecore.SnapshotEvents(session.binding.Generation, item.source.topic, resourcecore.WatchSnapshot{ResourceVersion: state.resourceVersion, Items: state.items})
						if err != nil {
							session.publishTerminal(resourcecore.StreamEvent{Event: "reset", Topic: item.source.topic, Generation: session.binding.Generation, Reason: "snapshot_too_large", RefetchRequired: true})
							return
						}
						state.complete = true
						state.delivering = true
						// Paced delivery runs off the session loop: the loop
						// must keep draining the watch subscriptions while the
						// bounded consumers catch up, and this topic's deltas
						// keep buffering until the flush signal arrives.
						session.deliverSnapshot(item.source.topic, state, chunks)
					}
					continue
				}
				session.mu.Lock()
				buffering := !state.complete || state.delivering
				session.mu.Unlock()
				if buffering {
					if !state.buffer(event) {
						session.publishTerminal(resourcecore.StreamEvent{Event: "reset", Topic: item.source.topic, Generation: session.binding.Generation, Reason: "slow_consumer", RefetchRequired: true})
						return
					}
					continue
				}
				if !session.publish(event) {
					return
				}
			}
			if !session.publish(event) {
				return
			}
		}
	}
}

type resourceTopicSnapshot struct {
	expected        int
	finalSources    map[string]struct{}
	finalNamespaces map[string]int
	previewSent     int
	items           []resourcecore.TopicObject
	resourceVersion string
	complete        bool
	// delivering marks the async paced delivery of the transactional
	// snapshot chunks. While it holds, this topic's live deltas keep
	// buffering in the same bounded buffer used before completion so the
	// chunk order on the wire stays transactional.
	delivering    bool
	buffered      []resourcecore.StreamEvent
	bufferedBytes int
	itemBytes     int
}

func (state *resourceTopicSnapshot) addItems(items []resourcecore.TopicObject) bool {
	if len(state.items)+len(items) > resourcecore.MaximumSnapshotItems {
		return false
	}
	for _, item := range items {
		encoded, err := json.Marshal(item)
		if err != nil || state.itemBytes+len(encoded)+1 > resourcecore.MaximumSnapshotBytes {
			return false
		}
		state.itemBytes += len(encoded) + 1
	}
	state.items = append(state.items, items...)
	return true
}

func (state *resourceTopicSnapshot) buffer(event resourcecore.StreamEvent) bool {
	encoded, _ := json.Marshal(event)
	wireBytes := len(encoded) + 64
	if len(state.buffered) >= resourcecore.MaximumStreamQueueEvents || state.bufferedBytes+wireBytes > resourcecore.MaximumStreamQueueBytes {
		return false
	}
	state.buffered = append(state.buffered, event)
	state.bufferedBytes += wireBytes
	return true
}

func newResourceReplayClient() *resourceReplayClient {
	return &resourceReplayClient{signal: make(chan struct{}, 1), queue: []resourceReplayDelivery{}}
}

// pendingBytes reports the undelivered wire bytes queued for this client so
// the snapshot publisher can yield before overflowing the bounded queue.
func (client *resourceReplayClient) pendingBytes() int {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.bytes
}

// paceSnapshotDelivery waits until every attached client drained below the
// snapshot watermark before the next chunk. A consumer showing progress
// extends its own budget, so a slow-but-alive reader is never punished; a
// consumer that never drains publishes anyway once the budget expires, which
// then surfaces as that client's documented slow_consumer terminal in
// bounded time instead of an unbounded intermediate phase (face two).
func (session *resourceStreamSession) paceSnapshotDelivery(ctx context.Context) bool {
	budget := session.handler.snapshotPaceBudget
	if budget <= 0 {
		budget = defaultSnapshotPaceBudget
	}
	totalDeadline := session.handler.now().Add(maxSnapshotDeliveryWait)
	pending := session.maxClientPending()
	for pending > snapshotDrainWatermarkBytes {
		if pending < 0 || session.ctx.Err() != nil {
			return false
		}
		if !session.handler.now().Before(totalDeadline) {
			return true
		}
		deadline := session.handler.now().Add(budget)
		for session.handler.now().Before(deadline) {
			select {
			case <-ctx.Done():
				return false
			case <-time.After(snapshotPaceStep):
			}
			next := session.maxClientPending()
			if next < 0 || session.ctx.Err() != nil {
				return false
			}
			if next != pending {
				// Any movement counts as progress: the reader is alive.
				pending = next
				deadline = session.handler.now().Add(budget)
			}
			if next <= snapshotDrainWatermarkBytes {
				return true
			}
		}
		return true
	}
	return true
}

// maxClientPending returns the largest undelivered wire bytes across the
// attached clients, or -1 when the session already reached a terminal state.
func (session *resourceStreamSession) maxClientPending() int {
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.expired || session.terminal != nil {
		return -1
	}
	pending := 0
	for client := range session.clients {
		if value := client.pendingBytes(); value > pending {
			pending = value
		}
	}
	return pending
}

// deliverSnapshot publishes the transactional snapshot chunks from a separate
// goroutine so pacing never stalls the session loop: the loop keeps draining
// the watch subscriptions and buffering this topic's live deltas, and the
// chunk order on the wire stays transactional.
func (session *resourceStreamSession) deliverSnapshot(topic resourcecore.Topic, state *resourceTopicSnapshot, chunks []resourcecore.StreamEvent) {
	go func() {
		for _, chunk := range chunks {
			if !session.paceSnapshotDelivery(session.ctx) {
				return
			}
			if !session.publish(chunk) {
				return
			}
		}
		select {
		case session.deliveryDone <- topic:
		case <-session.ctx.Done():
		}
	}()
}

func (client *resourceReplayClient) push(entry resourcecore.ReplayEntry) bool {
	encoded, _ := json.Marshal(entry.Event)
	wireBytes := len(encoded) + len(entry.ID) + 64
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.closed || len(client.queue) >= resourcecore.MaximumStreamQueueEvents || client.bytes+wireBytes > resourcecore.MaximumStreamQueueBytes {
		return false
	}
	client.queue = append(client.queue, resourceReplayDelivery{entry: entry, bytes: wireBytes})
	client.bytes += wireBytes
	select {
	case client.signal <- struct{}{}:
	default:
	}
	return true
}

func (client *resourceReplayClient) forceTerminal(event resourcecore.StreamEvent) {
	encoded, _ := json.Marshal(event)
	delivery := resourceReplayDelivery{entry: resourcecore.ReplayEntry{Event: event}, terminal: true, bytes: len(encoded) + 64}
	client.mu.Lock()
	if client.closed {
		client.mu.Unlock()
		return
	}
	client.queue = []resourceReplayDelivery{delivery}
	client.bytes = delivery.bytes
	client.closed = true
	select {
	case client.signal <- struct{}{}:
	default:
	}
	client.mu.Unlock()
}

func (client *resourceReplayClient) pushTerminal(event resourcecore.StreamEvent) {
	encoded, _ := json.Marshal(event)
	delivery := resourceReplayDelivery{entry: resourcecore.ReplayEntry{Event: event}, terminal: true, bytes: len(encoded) + 64}
	client.mu.Lock()
	if client.closed {
		client.mu.Unlock()
		return
	}
	if len(client.queue) >= resourcecore.MaximumStreamQueueEvents || client.bytes+delivery.bytes > resourcecore.MaximumStreamQueueBytes {
		client.queue = []resourceReplayDelivery{delivery}
		client.bytes = delivery.bytes
	} else {
		client.queue = append(client.queue, delivery)
		client.bytes += delivery.bytes
	}
	client.closed = true
	select {
	case client.signal <- struct{}{}:
	default:
	}
	client.mu.Unlock()
}

func (client *resourceReplayClient) next(ctx context.Context) (resourceReplayDelivery, error) {
	for {
		client.mu.Lock()
		if len(client.queue) > 0 {
			delivery := client.queue[0]
			client.queue = client.queue[1:]
			client.bytes -= delivery.bytes
			client.mu.Unlock()
			return delivery, nil
		}
		closed := client.closed
		client.mu.Unlock()
		if closed {
			return resourceReplayDelivery{}, io.EOF
		}
		select {
		case <-ctx.Done():
			return resourceReplayDelivery{}, ctx.Err()
		case <-client.signal:
		}
	}
}

func (client *resourceReplayClient) close() {
	client.mu.Lock()
	if !client.closed {
		client.closed = true
		select {
		case client.signal <- struct{}{}:
		default:
		}
	}
	client.mu.Unlock()
}

func (session *resourceStreamSession) wireEvent(entry resourcecore.ReplayEntry, requestID string) sse.Event {
	event := entry.Event
	if event.Event == "reset" {
		return sse.Event{Type: "reset", Data: map[string]any{"streamId": session.streamID, "topic": event.Topic, "generation": session.binding.Generation, "reason": event.Reason, "message": "State continuity was lost.", "refetchRequired": true}}
	}
	if event.Event == "error" {
		payload := streamErrorPayload(&resourcecore.DomainError{Code: resourcecore.ErrorCode(event.Reason), Message: "The resource stream failed."}, session.binding.Generation, requestID)
		if event.Topic != "" {
			payload["topic"] = event.Topic
		}
		payload["streamId"] = session.streamID
		return sse.Event{Type: "error", Data: payload}
	}
	sequence := replaySequence(entry.ID)
	payload := map[string]any{"streamId": session.streamID, "topic": event.Topic, "generation": session.binding.Generation, "sequence": sequence, "observedAt": event.ObservedAt, "resourceVersion": event.ResourceVersion}
	if event.Event == "progress" {
		payload["snapshotId"], payload["items"] = session.snapshotIDs[event.Topic], event.Items
		payload["completedNamespaces"], payload["requestedNamespaces"] = event.CompletedNamespaces, event.RequestedNamespaces
	} else if event.Event == "snapshot" {
		payload["snapshotId"], payload["chunk"], payload["final"], payload["items"] = session.snapshotIDs[event.Topic], event.Chunk, event.Final, event.Items
	} else if event.Event == "refreshed" {
		payload["reason"], payload["refetchRequired"] = event.Reason, event.RefetchRequired
	} else if event.Event == "deleted" {
		payload["object"] = event.Deleted
	} else {
		payload["object"] = event.Object
	}
	return sse.Event{ID: entry.ID, Type: event.Event, Data: payload}
}

func replaySequence(id string) uint64 {
	parts := strings.Split(id, ".")
	if len(parts) != 3 {
		return 0
	}
	value, _ := strconv.ParseUint(parts[2], 36, 64)
	return value
}
