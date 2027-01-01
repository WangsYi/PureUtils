//go:build windows

package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pureutils/plugins/purefind/usn"
)

// Options configures a PureFind Index Manager instance.
type Options struct {
	SnapshotPath            string
	PipeName                string
	SourceOverride          usn.VolumeSource // optional injection for isolated tests
	DisableDefaultUserRoots bool
	EnableNTFS              bool
	Volumes                 []string // drive letters, e.g. ["C", "D"]; empty = all fixed NTFS volumes
	ExtraFolders            []string
	ExcludePatterns         []string
	EnablePinyin            bool
	USNPollInterval         time.Duration
	MinMergeInterval        time.Duration
	MaxDirtyAge             time.Duration
	MergeQuietPeriod        time.Duration
	EmergencyMergeCooldown  time.Duration
	MinMergeDeltaNodes      int
	MaxDeltaNodes           int
	MaxDeltaBytes           int64
	OnChanged               func()
	OnMetaUpdated           func()
}

// Manager orchestrates Flat Arena indexing across:
//   - L1: Privileged PureUtilsUSN Windows Service (Named Pipe)
//   - L2: Direct elevated NTFS volume access / portable --find-helper pipe
//   - L3: Zero-UAC user-mode directory scanner + ReadDirectoryChangesW watchers
type Manager struct {
	mu      sync.RWMutex
	opts    Options
	index   *Index
	meta    *MetaCache
	nextFRN atomic.Uint64

	mode         IndexMode
	indexing     bool
	serviceAvail bool
	lastError    string
	lastSync     time.Time

	helperClient usn.VolumeSource

	ctx           context.Context
	cancel        context.CancelFunc
	loopCancel    context.CancelFunc
	watchers      []*dirWatcher
	runWg         sync.WaitGroup
	reindexReq    chan struct{}
	started       bool
	stopped       bool
	snapshotDirty atomic.Bool
	frecencyDirty atomic.Bool

	dirtyMu        sync.Mutex
	dirtySince     time.Time
	lastMutationAt time.Time
	lastPersistAt  time.Time
	persistCount   atomic.Int64
}

// NewManager initializes a PureFind engine Manager.
func NewManager(opts Options) *Manager {
	if opts.PipeName == "" {
		opts.PipeName = usn.DefaultPipeName
	}
	if opts.USNPollInterval <= 0 {
		opts.USNPollInterval = 900 * time.Millisecond
	}
	if opts.MinMergeInterval <= 0 {
		opts.MinMergeInterval = 15 * time.Minute
	}
	if opts.MaxDirtyAge <= 0 {
		opts.MaxDirtyAge = 30 * time.Minute
	}
	if opts.MergeQuietPeriod <= 0 {
		opts.MergeQuietPeriod = 30 * time.Second
	}
	if opts.EmergencyMergeCooldown <= 0 {
		opts.EmergencyMergeCooldown = 2 * time.Minute
	}
	if opts.MinMergeDeltaNodes <= 0 {
		opts.MinMergeDeltaNodes = 500
	}
	if opts.MaxDeltaNodes <= 0 {
		opts.MaxDeltaNodes = 20000
	}
	if opts.MaxDeltaBytes <= 0 {
		opts.MaxDeltaBytes = 8 << 20
	}
	m := &Manager{
		opts:       opts,
		index:      NewIndex(),
		mode:       ModeUserFallback,
		reindexReq: make(chan struct{}, 1),
	}
	m.nextFRN.Store(userFRNBase)
	m.meta = NewMetaCache(opts.OnMetaUpdated)
	return m
}

// PersistCount returns the number of full snapshot persist/merge writes performed in this session.
func (m *Manager) PersistCount() int64 {
	return m.persistCount.Load()
}

func (m *Manager) noteVolumeMutation() {
	now := time.Now()
	m.dirtyMu.Lock()
	if m.dirtySince.IsZero() {
		m.dirtySince = now
	}
	m.lastMutationAt = now
	m.dirtyMu.Unlock()
	m.snapshotDirty.Store(true)
}

func (m *Manager) markPersisted(now time.Time) {
	m.dirtyMu.Lock()
	m.dirtySince = time.Time{}
	m.lastPersistAt = now
	m.dirtyMu.Unlock()
	m.snapshotDirty.Store(false)
	m.frecencyDirty.Store(false)
	m.persistCount.Add(1)
}

// Start launches background snapshot loading, index synchronization, and
// real-time filesystem watchers without blocking the UI thread on disk I/O.
func (m *Manager) Start() error {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return nil
	}
	m.started = true
	m.stopped = false
	m.ctx, m.cancel = context.WithCancel(context.Background())
	snapPath := m.opts.SnapshotPath
	m.mu.Unlock()

	m.runWg.Add(1)
	go m.runLoop(snapPath)
	return nil
}

// Stop shuts down sync loops and directory watchers cleanly and persists the index snapshot.
func (m *Manager) Stop() {
	m.mu.Lock()
	if !m.started || m.stopped {
		m.mu.Unlock()
		if m.meta != nil {
			m.meta.Close()
		}
		return
	}
	m.stopped = true
	cancel := m.cancel
	loopCancel := m.loopCancel
	snapPath := m.opts.SnapshotPath
	m.mu.Unlock()

	if loopCancel != nil {
		loopCancel()
	}
	if cancel != nil {
		cancel()
	}
	m.stopWatchers()
	m.runWg.Wait()
	if m.meta != nil {
		m.meta.Close()
	}
	if m.index != nil {
		_, deltaNodes, _ := m.index.MappingStats()
		if snapPath != "" && (deltaNodes > 0 || m.snapshotDirty.Load() || m.frecencyDirty.Load()) {
			if err := m.index.SaveAndClose(snapPath); err == nil {
				m.markPersisted(time.Now())
			}
		} else {
			m.index.Close()
		}
	}
}

// ApplyOptions updates configuration and triggers a clean background resync when indexing scope changes.
func (m *Manager) ApplyOptions(opts Options) {
	m.mu.Lock()
	if opts.PipeName == "" {
		opts.PipeName = m.opts.PipeName
	}
	if opts.USNPollInterval <= 0 {
		opts.USNPollInterval = m.opts.USNPollInterval
	}
	if opts.MinMergeInterval <= 0 {
		opts.MinMergeInterval = m.opts.MinMergeInterval
	}
	if opts.MaxDirtyAge <= 0 {
		opts.MaxDirtyAge = m.opts.MaxDirtyAge
	}
	if opts.MergeQuietPeriod <= 0 {
		opts.MergeQuietPeriod = m.opts.MergeQuietPeriod
	}
	if opts.EmergencyMergeCooldown <= 0 {
		opts.EmergencyMergeCooldown = m.opts.EmergencyMergeCooldown
	}
	if opts.MinMergeDeltaNodes <= 0 {
		opts.MinMergeDeltaNodes = m.opts.MinMergeDeltaNodes
	}
	if opts.MaxDeltaNodes <= 0 {
		opts.MaxDeltaNodes = m.opts.MaxDeltaNodes
	}
	if opts.MaxDeltaBytes <= 0 {
		opts.MaxDeltaBytes = m.opts.MaxDeltaBytes
	}
	if opts.SnapshotPath == "" {
		opts.SnapshotPath = m.opts.SnapshotPath
	}
	if opts.SourceOverride == nil {
		opts.SourceOverride = m.opts.SourceOverride
	}
	if opts.OnChanged == nil {
		opts.OnChanged = m.opts.OnChanged
	}
	if opts.OnMetaUpdated == nil {
		opts.OnMetaUpdated = m.opts.OnMetaUpdated
	}
	opts.DisableDefaultUserRoots = m.opts.DisableDefaultUserRoots

	changedScope := opts.EnableNTFS != m.opts.EnableNTFS ||
		opts.EnablePinyin != m.opts.EnablePinyin ||
		!slices.Equal(opts.Volumes, m.opts.Volumes) ||
		!slices.Equal(opts.ExtraFolders, m.opts.ExtraFolders) ||
		!slices.Equal(opts.ExcludePatterns, m.opts.ExcludePatterns)
	m.opts = opts
	started := m.started && !m.stopped
	m.mu.Unlock()

	if started && changedScope {
		m.TriggerReindex()
	}
}

// AttachHelperSource injects a temporary portable `--find-helper` USN pipe source and restarts sync.
func (m *Manager) AttachHelperSource(src usn.VolumeSource) {
	m.mu.Lock()
	m.helperClient = src
	started := m.started && !m.stopped
	m.mu.Unlock()
	if started {
		m.TriggerReindex()
	}
}

// TriggerReindex wakes the sync loop to rebuild or re-evaluate active engine sources.
func (m *Manager) TriggerReindex() {
	m.mu.Lock()
	lc := m.loopCancel
	m.mu.Unlock()
	if lc != nil {
		lc()
	}
	select {
	case m.reindexReq <- struct{}{}:
	default:
	}
}

// RecordLaunch records a file/app launch to boost future relevance ranking.
func (m *Manager) RecordLaunch(fullPath string) {
	if m.index != nil {
		m.index.RecordLaunch(fullPath)
		m.frecencyDirty.Store(true)
	}
}

// InvalidateMeta removes a deleted/renamed file from the lazy stat cache.
func (m *Manager) InvalidateMeta(path string) {
	if m.meta != nil {
		m.meta.Invalidate(path)
	}
}

// ClearMetaCache releases all cached file size/mtime metadata entries.
func (m *Manager) ClearMetaCache() {
	if m.meta != nil {
		m.meta.Clear()
	}
}

// Search queries the live Flat Arena index cleanly with context cancellation and lazy metadata lookup.
func (m *Manager) Search(ctx context.Context, req SearchRequest) SearchResponse {
	if m.index == nil {
		return SearchResponse{}
	}
	m.mu.RLock()
	enablePy := m.opts.EnablePinyin
	m.mu.RUnlock()

	var lookup func(string) FileMeta
	if m.meta != nil {
		pq := ParseQueryWithOptions(req.Query, QueryOptions{
			MatchCase:      req.MatchCase,
			MatchWholeWord: req.MatchWholeWord,
			MatchPath:      req.MatchPath,
			UseRegex:       req.UseRegex,
		})
		if req.SortBy == SortSize || req.SortBy == SortModTime || pq.NeedsMeta() {
			lookup = m.meta.LookupSync
		} else {
			lookup = m.meta.LookupCached
		}
	}
	return m.index.Search(ctx, req, enablePy, lookup)
}

// LookupRowMeta asynchronously resolves or fetches cached size & mtime for one path.
func (m *Manager) LookupRowMeta(path string) (FileMeta, bool) {
	if m.meta == nil {
		return FileMeta{}, false
	}
	return m.meta.Lookup(path)
}

// Stats returns live index statistics, active mode, memory estimate, and per-volume counts.
func (m *Manager) Stats() Stats {
	files, dirs, volCnt, memBytes, vols := m.index.SnapshotStats()
	mappedBytes, deltaNodes, _ := m.index.MappingStats()
	m.mu.RLock()
	mode := m.mode
	indexing := m.indexing
	svcAvail := m.serviceAvail
	lastErr := m.lastError
	lastSync := m.lastSync
	m.mu.RUnlock()

	return Stats{
		TotalFiles:     files,
		TotalDirs:      dirs,
		VolumeCount:    volCnt,
		ApproxMemBytes: memBytes,
		MappedBytes:    mappedBytes,
		DeltaNodes:     deltaNodes,
		Mode:           mode,
		Indexing:       indexing,
		ServiceAvail:   svcAvail,
		LastError:      lastErr,
		LastSync:       lastSync,
		Volumes:        vols,
	}
}

func (m *Manager) excludeSet() map[string]struct{} {
	m.mu.RLock()
	pats := append([]string(nil), m.opts.ExcludePatterns...)
	m.mu.RUnlock()
	if len(pats) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(pats))
	for _, p := range pats {
		p = strings.ToLower(strings.TrimSpace(p))
		if p != "" {
			out[p] = struct{}{}
		}
	}
	return out
}

func (m *Manager) runLoop(snapPath string) {
	defer m.runWg.Done()
	if snapPath != "" && m.ctx.Err() == nil {
		if err := m.index.LoadSnapshot(snapPath); err == nil {
			now := time.Now()
			m.mu.Lock()
			m.lastSync = now
			m.mu.Unlock()
			m.dirtyMu.Lock()
			m.lastPersistAt = now
			m.dirtySince = time.Time{}
			m.dirtyMu.Unlock()
			m.snapshotDirty.Store(false)
			m.frecencyDirty.Store(false)
			m.notifyChanged()
		}
	}
	for {
		if m.ctx.Err() != nil {
			return
		}
		// Drain pending reindex signals before running cycle.
		for {
			select {
			case <-m.reindexReq:
			default:
				goto startCycle
			}
		}
	startCycle:
		cycleCtx, cycleCancel := context.WithCancel(m.ctx)
		m.mu.Lock()
		m.loopCancel = cycleCancel
		m.mu.Unlock()

		m.runCycle(cycleCtx)
		cycleCancel()

		if m.ctx.Err() != nil {
			return
		}
		select {
		case <-m.ctx.Done():
			return
		case <-m.reindexReq:
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (m *Manager) runCycle(ctx context.Context) {
	m.setIndexing(true)
	src, mode, svcAvail := m.selectNTFSBackend(ctx)
	m.mu.Lock()
	m.mode = mode
	m.serviceAvail = svcAvail
	m.lastError = ""
	enablePy := m.opts.EnablePinyin
	m.mu.Unlock()

	excludes := m.excludeSet()
	var indexedNTFSLetters []byte
	didBulk := false

	if src != nil {
		vols, err := src.ListVolumes(ctx)
		if err != nil {
			m.setLastError(err.Error())
		} else {
			selectedVols := m.filterVolumes(vols)
			var nextVolumes []*VolumeIndex

			// Reuse any matching NTFS shards already loaded from snapshot to support fast incremental USN catch-up.
			snapMap := make(map[byte]*VolumeIndex)
			m.index.mu.RLock()
			for _, ev := range m.index.volumes {
				if ev.IsNTFS {
					snapMap[ev.Letter] = ev
				}
			}
			m.index.mu.RUnlock()

			for _, v := range selectedVols {
				if ctx.Err() != nil {
					m.setIndexing(false)
					return
				}
				indexedNTFSLetters = append(indexedNTFSLetters, v.Letter)

				if cached, ok := snapMap[v.Letter]; ok && cached.Serial == v.Serial && cached.JournalID == v.JournalID && cached.JournalID != 0 {
					appliedAny := false
					nextUsn, rerr := src.ReadUSN(ctx, v.Letter, cached.JournalID, cached.NextUsn, func(evs []usn.USNEvent) error {
						if len(evs) > 0 {
							appliedAny = true
							m.index.MutateVolume(v.Letter, "", func(vi *VolumeIndex) {
								vi.ApplyUSNEvents(evs, enablePy, excludes)
							})
						}
						return nil
					})
					if rerr == nil {
						m.index.MutateVolume(v.Letter, "", func(vi *VolumeIndex) {
							if nextUsn > vi.NextUsn {
								vi.NextUsn = nextUsn
							}
						})
						if appliedAny {
							m.noteVolumeMutation()
						}
						nextVolumes = append(nextVolumes, cached)
						continue
					}
				}

				vi := NewVolumeIndex(v, "", true)
				resVol, eerr := src.EnumVolume(ctx, v.Letter, func(recs []usn.Record) error {
					vi.AddBulkRecords(recs, enablePy)
					return nil
				})
				if eerr != nil {
					m.setLastError(eerr.Error())
					if cached, ok := snapMap[v.Letter]; ok {
						nextVolumes = append(nextVolumes, cached)
					}
					continue
				}
				vi.JournalID = resVol.JournalID
				vi.NextUsn = resVol.NextUsn
				if resVol.RootFRN != 0 {
					vi.RootFRN = resVol.RootFRN
				}
				vi.FinishBulkLoad(excludes)
				nextVolumes = append(nextVolumes, vi)
				didBulk = true
				m.snapshotDirty.Store(true)
			}

			if len(nextVolumes) > 0 {
				m.index.SetVolumes(nextVolumes)
				m.markSynced()
			} else if mode != ModeUserFallback {
				// No NTFS volumes enumerated; fall back cleanly.
				src = nil
				mode = ModeUserFallback
				m.mu.Lock()
				m.mode = ModeUserFallback
				m.mu.Unlock()
			}
		}
	}

	// Index ExtraFolders (and UserFallback roots when NTFS backend is unavailable).
	fallbackVols, watchers := m.buildFolderFallbacks(ctx, mode == ModeUserFallback, indexedNTFSLetters, excludes)
	if len(fallbackVols) > 0 || src == nil {
		if len(fallbackVols) > 0 {
			didBulk = true
		}
		m.index.ReplaceFallbackVolumes(src != nil, fallbackVols)
		m.markSynced()
	}

	m.replaceWatchers(watchers)
	m.setIndexing(false)
	m.notifyChanged()

	if snapPath := m.opts.SnapshotPath; snapPath != "" && didBulk {
		if err := m.index.SaveAndRemap(snapPath); err == nil {
			m.markPersisted(time.Now())
		}
	}
	if didBulk && m.index != nil {
		files, dirs, _, _, _ := m.index.SnapshotStats()
		if files+dirs >= 4096 {
			runtime.GC()
			debug.FreeOSMemory()
		}
	}

	// Steady-state USN incremental sync loop.
	poll := m.opts.USNPollInterval
	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			m.stopWatchers()
			return
		case <-ticker.C:
			if src == nil {
				// Periodically detect if the user installed and started PureUtilsUSN outside this process.
				if m.opts.EnableNTFS && !m.opts.DisableDefaultUserRoots {
					if pingClient, ok := m.tryPingService(ctx); ok {
						_ = pingClient
						return
					}
				}
				continue
			}

			hadEvents := false
			var needRescan bool
			for _, letter := range indexedNTFSLetters {
				var journalID uint64
				var curUsn int64
				found := m.index.MutateVolume(letter, "", func(vi *VolumeIndex) {
					journalID = vi.JournalID
					curUsn = vi.NextUsn
				})
				if !found || journalID == 0 {
					continue
				}
				var pending []usn.USNEvent
				nextUsn, err := src.ReadUSN(ctx, letter, journalID, curUsn, func(batch []usn.USNEvent) error {
					pending = append(pending, batch...)
					return nil
				})
				if err != nil {
					if errors.Is(err, usn.ErrJournalWrapped) || errors.Is(err, usn.ErrAccessDenied) {
						needRescan = true
						break
					}
					// Pipe disconnected (e.g. helper exited or service restarted).
					m.setLastError(err.Error())
					needRescan = true
					break
				}
				if len(pending) > 0 {
					hadEvents = true
					var invalidatePaths []string
					m.index.MutateVolume(letter, "", func(vi *VolumeIndex) {
						seenFRN := make(map[uint64]struct{}, len(pending))
						for _, ev := range pending {
							if ev.FRN == 0 {
								continue
							}
							seenFRN[ev.FRN] = struct{}{}
							if idx, ok := vi.FindByFRN(ev.FRN); ok {
								invalidatePaths = append(invalidatePaths, vi.BuildPath(idx))
							}
						}
						vi.ApplyUSNEvents(pending, enablePy, excludes)
						if nextUsn > vi.NextUsn {
							vi.NextUsn = nextUsn
						}
						for frn := range seenFRN {
							if idx, ok := vi.FindByFRN(frn); ok {
								invalidatePaths = append(invalidatePaths, vi.BuildPath(idx))
							}
						}
					})
					for _, fp := range invalidatePaths {
						m.InvalidateMeta(fp)
					}
				} else if nextUsn > curUsn {
					m.index.MutateVolume(letter, "", func(vi *VolumeIndex) {
						if nextUsn > vi.NextUsn {
							vi.NextUsn = nextUsn
						}
					})
				}
			}
			if needRescan {
				return
			}
			if hadEvents {
				m.markSynced()
				m.noteVolumeMutation()
				m.notifyChanged()
			}
			m.maybeMergeAndPersist(time.Now())
		}
	}
}

func (m *Manager) maybeMergeAndPersist(now time.Time) {
	m.mu.RLock()
	snapPath := m.opts.SnapshotPath
	minInterval := m.opts.MinMergeInterval
	maxDirtyAge := m.opts.MaxDirtyAge
	quietPeriod := m.opts.MergeQuietPeriod
	emergencyCooldown := m.opts.EmergencyMergeCooldown
	minDeltaNodes := m.opts.MinMergeDeltaNodes
	maxDeltaNodes := m.opts.MaxDeltaNodes
	maxDeltaBytes := m.opts.MaxDeltaBytes
	m.mu.RUnlock()

	if snapPath == "" || m.index == nil {
		return
	}
	_, deltaOps, deltaBytes := m.index.MappingStats()
	if deltaOps == 0 {
		return
	}

	m.dirtyMu.Lock()
	dirtySince := m.dirtySince
	lastMutationAt := m.lastMutationAt
	lastPersistAt := m.lastPersistAt
	m.dirtyMu.Unlock()

	shouldMerge := false
	overDeltaCap := (maxDeltaNodes > 0 && deltaOps >= maxDeltaNodes) ||
		(maxDeltaBytes > 0 && deltaBytes >= maxDeltaBytes)
	if overDeltaCap {
		emergencyQuiet := quietPeriod
		if emergencyQuiet > 5*time.Second {
			emergencyQuiet = 5 * time.Second
		}
		hardOverflow := maxDeltaNodes > 0 && deltaOps >= 2*maxDeltaNodes
		if (lastPersistAt.IsZero() || now.Sub(lastPersistAt) >= emergencyCooldown) &&
			(hardOverflow || lastMutationAt.IsZero() || now.Sub(lastMutationAt) >= emergencyQuiet) {
			shouldMerge = true
		}
	} else {
		quietOK := lastMutationAt.IsZero() || now.Sub(lastMutationAt) >= quietPeriod
		intervalOK := lastPersistAt.IsZero() || now.Sub(lastPersistAt) >= minInterval
		maxAgeTriggered := !dirtySince.IsZero() && maxDirtyAge > 0 && now.Sub(dirtySince) >= maxDirtyAge
		hardAgeFallback := !dirtySince.IsZero() && maxDirtyAge > 0 && now.Sub(dirtySince) >= 2*maxDirtyAge && deltaOps >= minDeltaNodes
		if intervalOK && ((quietOK && (deltaOps >= minDeltaNodes || maxAgeTriggered)) || hardAgeFallback) {
			shouldMerge = true
		}
	}
	if !shouldMerge {
		return
	}

	if err := m.index.SaveAndRemap(snapPath); err == nil {
		m.markPersisted(now)
		if deltaOps >= 4096 {
			runtime.GC()
			debug.FreeOSMemory()
		}
	}
}

func (m *Manager) selectNTFSBackend(ctx context.Context) (src usn.VolumeSource, mode IndexMode, svcAvail bool) {
	m.mu.RLock()
	enableNTFS := m.opts.EnableNTFS
	override := m.opts.SourceOverride
	helper := m.helperClient
	m.mu.RUnlock()

	if !enableNTFS {
		return nil, ModeUserFallback, false
	}
	if override != nil {
		return override, ModeDirectNTFS, false
	}
	if cli, ok := m.tryPingService(ctx); ok {
		return cli, ModeService, true
	}
	if helper != nil {
		if pingCli, ok := helper.(*usn.PipeClient); ok {
			pctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
			_, perr := pingCli.Ping(pctx)
			cancel()
			if perr == nil {
				return helper, ModeHelper, false
			}
		} else {
			return helper, ModeHelper, false
		}
	}
	installed, running, _, _ := usn.ServiceStatus()
	svcAvail = installed && running
	if isProcessElevated() {
		return usn.NewNativeVolumeSource(), ModeDirectNTFS, svcAvail
	}
	return nil, ModeUserFallback, svcAvail
}

func (m *Manager) tryPingService(ctx context.Context) (*usn.PipeClient, bool) {
	cli := usn.NewPipeClient(m.opts.PipeName)
	pctx, cancel := context.WithTimeout(ctx, usn.DefaultDialTimeout)
	defer cancel()
	if _, err := cli.Ping(pctx); err == nil {
		return cli, true
	}
	return nil, false
}

func (m *Manager) filterVolumes(vols []usn.VolumeInfo) []usn.VolumeInfo {
	m.mu.RLock()
	wanted := append([]string(nil), m.opts.Volumes...)
	m.mu.RUnlock()
	if len(wanted) == 0 {
		return vols
	}
	allow := make(map[byte]struct{}, len(wanted))
	for _, w := range wanted {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		ch := w[0]
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		allow[ch] = struct{}{}
	}
	var out []usn.VolumeInfo
	for _, v := range vols {
		if _, ok := allow[v.Letter]; ok {
			out = append(out, v)
		}
	}
	return out
}

func (m *Manager) buildFolderFallbacks(
	ctx context.Context,
	includeDefaultUsers bool,
	ntfsLetters []byte,
	excludes map[string]struct{},
) ([]*VolumeIndex, []*dirWatcher) {
	m.mu.RLock()
	extra := append([]string(nil), m.opts.ExtraFolders...)
	disableDefaults := m.opts.DisableDefaultUserRoots
	enablePy := m.opts.EnablePinyin
	m.mu.RUnlock()

	var candidates []string
	if includeDefaultUsers && !disableDefaults {
		candidates = append(candidates, DefaultUserRoots()...)
	}
	candidates = append(candidates, extra...)
	roots := dedupeExistingDirs(candidates)
	if len(roots) == 0 {
		return nil, nil
	}

	ntfsSet := make(map[byte]struct{}, len(ntfsLetters))
	for _, l := range ntfsLetters {
		ntfsSet[l] = struct{}{}
	}

	var filteredRoots []string
	for _, r := range roots {
		vol := filepath.VolumeName(r)
		if len(vol) == 2 && vol[1] == ':' {
			ch := vol[0]
			if ch >= 'a' && ch <= 'z' {
				ch -= 'a' - 'A'
			}
			if _, covered := ntfsSet[ch]; covered {
				continue
			}
		}
		filteredRoots = append(filteredRoots, r)
	}

	var vols []*VolumeIndex
	var watchers []*dirWatcher
	for _, root := range filteredRoots {
		if ctx.Err() != nil {
			break
		}
		vi, pathMap, err := scanDirectoryIntoVolume(ctx, root, &m.nextFRN, enablePy, excludes)
		if err != nil || vi == nil {
			continue
		}
		vols = append(vols, vi)
		if w, werr := startDirWatcher(ctx, root, m.index, pathMap, &m.nextFRN, enablePy, excludes, func() {
			m.markSynced()
			m.noteVolumeMutation()
			m.notifyChanged()
		}); werr == nil {
			watchers = append(watchers, w)
		}
	}
	return vols, watchers
}

func (m *Manager) replaceWatchers(next []*dirWatcher) {
	m.stopWatchers()
	m.mu.Lock()
	m.watchers = next
	m.mu.Unlock()
}

func (m *Manager) stopWatchers() {
	m.mu.Lock()
	ws := m.watchers
	m.watchers = nil
	m.mu.Unlock()
	for _, w := range ws {
		w.Stop()
	}
}

func (m *Manager) setIndexing(v bool) {
	m.mu.Lock()
	m.indexing = v
	m.mu.Unlock()
}

func (m *Manager) setLastError(msg string) {
	m.mu.Lock()
	m.lastError = msg
	m.mu.Unlock()
}

func (m *Manager) markSynced() {
	m.mu.Lock()
	m.lastSync = time.Now()
	m.mu.Unlock()
}

func (m *Manager) notifyChanged() {
	m.mu.RLock()
	fn := m.opts.OnChanged
	m.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

func isProcessElevated() bool {
	// Checked lazily through os.Open(`\\.\PhysicalDrive0`)? No, avoid disk IO:
	// use usn token check via ServiceStatus? No, check Windows token via usn helper?
	// Actually we can call windows.GetCurrentProcessToken().IsElevated() in a small helper below.
	return currentProcessElevated()
}

var _ = os.ErrNotExist
