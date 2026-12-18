package app

import (
	"net/http"
	"sort"
	"time"

	"github.com/managed-dns/controller/internal/mosdnsclient"
	"github.com/managed-dns/controller/internal/queryingest"
)

type upstreamNodeStat struct {
	Tag              string  `json:"tag"`
	Addr             string  `json:"addr"`
	Priority         int     `json:"priority"`
	Weight           int     `json:"weight"`
	TimeoutMS        int     `json:"timeout_ms"`
	EnablePipeline   bool    `json:"enable_pipeline"`
	EnableHTTP3      bool    `json:"enable_http3"`
	Status           string  `json:"status"`
	QueryCount       int64   `json:"query_count"`
	QueryShare       float64 `json:"query_share"`
	AvgLatencyUS     float64 `json:"avg_latency_us"`
	MaxLatencyUS     int64   `json:"max_latency_us"`
	ErrorCount       int64   `json:"error_count"`
	ErrorRate        float64 `json:"error_rate"`
	RecentQueryCount int64   `json:"recent_query_count"`
	RecentErrorCount int64   `json:"recent_error_count"`
	LastSeenAtMS     int64   `json:"last_seen_at_ms"`
	LastSuccessAtMS  int64   `json:"last_success_at_ms"`
	LastErrorAtMS    int64   `json:"last_error_at_ms"`
}

type upstreamGroupStat struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Enabled    bool               `json:"enabled"`
	Mode       string             `json:"mode"`
	Configured bool               `json:"configured"`
	InFlight   int64              `json:"in_flight"`
	Limit      int                `json:"limit"`
	QueryCount int64              `json:"query_count"`
	QueryShare float64            `json:"query_share"`
	Upstreams  []upstreamNodeStat `json:"upstreams"`
}

type upstreamRemovedStat struct {
	GroupID string `json:"group_id"`
	upstreamNodeStat
}

type upstreamStatsResponse struct {
	WindowHours    int                   `json:"window_hours"`
	UpdatedAtMS    int64                 `json:"updated_at_ms"`
	TotalForwarded int64                 `json:"total_forwarded"`
	Groups         []upstreamGroupStat   `json:"groups"`
	Unconfigured   []upstreamRemovedStat `json:"unconfigured"`
	RegistryError  string                `json:"registry_error,omitempty"`
}

// upstreamHealth derives a display health status from the last-hour traffic
// and falls back to the full 24-hour window when a node has no recent traffic.
func upstreamHealth(enabled bool, usage queryingest.UpstreamUsage) string {
	if !enabled {
		return "disabled"
	}
	if usage.QueryCount == 0 {
		return "idle"
	}
	if usage.RecentQueryCount > 0 {
		if usage.RecentErrorCount*2 >= usage.RecentQueryCount {
			return "unhealthy"
		}
		return "healthy"
	}
	if usage.ErrorCount > 0 && usage.ErrorCount*2 >= usage.QueryCount {
		return "unhealthy"
	}
	return "idle"
}

func upstreamNodeStatFromUsage(tag, addr string, priority, weight, timeoutMS int, enablePipeline, enableHTTP3, enabled bool, usage queryingest.UpstreamUsage, total int64) upstreamNodeStat {
	stat := upstreamNodeStat{
		Tag:              tag,
		Addr:             addr,
		Priority:         priority,
		Weight:           weight,
		TimeoutMS:        timeoutMS,
		EnablePipeline:   enablePipeline,
		EnableHTTP3:      enableHTTP3,
		Status:           upstreamHealth(enabled, usage),
		QueryCount:       usage.QueryCount,
		AvgLatencyUS:     usage.AvgLatencyUS,
		MaxLatencyUS:     usage.MaxLatencyUS,
		ErrorCount:       usage.ErrorCount,
		RecentQueryCount: usage.RecentQueryCount,
		RecentErrorCount: usage.RecentErrorCount,
		LastSeenAtMS:     usage.LastSeenAtMS,
		LastSuccessAtMS:  usage.LastSuccessAtMS,
		LastErrorAtMS:    usage.LastErrorAtMS,
	}
	if total > 0 {
		stat.QueryShare = float64(usage.QueryCount) / float64(total)
	}
	if usage.QueryCount > 0 {
		stat.ErrorRate = float64(usage.ErrorCount) / float64(usage.QueryCount)
	}
	return stat
}

func (a *App) upstreamStats(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	usages, total, err := a.ingest.UpstreamUsage(ctx, 24*time.Hour)
	if err != nil {
		writeError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "读取上游统计失败")
		return
	}
	type usageKey struct{ group, tag string }
	usageByKey := make(map[usageKey]queryingest.UpstreamUsage, len(usages))
	for _, usage := range usages {
		usageByKey[usageKey{usage.GroupID, usage.UpstreamTag}] = usage
	}
	runtimeGroups := map[string]mosdnsclient.GroupRuntimeStatus{}
	if runtime, runtimeErr := a.ops.UpstreamRuntimeStatus(ctx); runtimeErr == nil {
		for _, group := range runtime.Groups {
			runtimeGroups[group.ID] = group
		}
	}

	response := upstreamStatsResponse{
		WindowHours:    24,
		UpdatedAtMS:    time.Now().UnixMilli(),
		TotalForwarded: total,
		Groups:         make([]upstreamGroupStat, 0),
		Unconfigured:   make([]upstreamRemovedStat, 0),
	}
	registry, registryErr := a.ops.UpstreamGroups(ctx)
	if registryErr != nil {
		// mosdns API 不可用时回退为按日志里的组/标签展示，避免整个概览页报错。
		response.RegistryError = registryErr.Error()
		byGroup := map[string][]upstreamNodeStat{}
		groupOrder := make([]string, 0)
		for _, usage := range usages {
			groupID := usage.GroupID
			if groupID == "" {
				groupID = "未分组"
			}
			if _, exists := byGroup[groupID]; !exists {
				groupOrder = append(groupOrder, groupID)
			}
			node := upstreamNodeStatFromUsage(usage.UpstreamTag, "", 0, 0, 0, false, false, true, usage, total)
			byGroup[groupID] = append(byGroup[groupID], node)
		}
		sort.Strings(groupOrder)
		for _, groupID := range groupOrder {
			nodes := byGroup[groupID]
			groupStat := upstreamGroupStat{ID: groupID, Name: groupID, Enabled: true, Configured: false, Upstreams: nodes}
			for _, node := range nodes {
				groupStat.QueryCount += node.QueryCount
			}
			if total > 0 {
				groupStat.QueryShare = float64(groupStat.QueryCount) / float64(total)
			}
			response.Groups = append(response.Groups, groupStat)
		}
	} else {
		consumed := make(map[usageKey]struct{}, len(usages))
		for _, group := range registry.Groups {
			groupStat := upstreamGroupStat{
				ID:         group.ID,
				Name:       group.Name,
				Enabled:    group.Enabled,
				Mode:       group.Mode,
				Configured: true,
				Upstreams:  make([]upstreamNodeStat, 0, len(group.Upstreams)),
			}
			if runtime, ok := runtimeGroups[group.ID]; ok {
				groupStat.InFlight = runtime.InFlight
				groupStat.Limit = runtime.Limit
			}
			for _, upstream := range group.Upstreams {
				key := usageKey{group.ID, upstream.Tag}
				usage := usageByKey[key]
				consumed[key] = struct{}{}
				node := upstreamNodeStatFromUsage(upstream.Tag, upstream.Addr, upstream.Priority, upstream.Weight, upstream.TimeoutMS, upstream.EnablePipeline, upstream.EnableHTTP3, group.Enabled, usage, total)
				groupStat.Upstreams = append(groupStat.Upstreams, node)
				groupStat.QueryCount += usage.QueryCount
			}
			if total > 0 {
				groupStat.QueryShare = float64(groupStat.QueryCount) / float64(total)
			}
			response.Groups = append(response.Groups, groupStat)
		}
		for _, usage := range usages {
			key := usageKey{usage.GroupID, usage.UpstreamTag}
			if _, ok := consumed[key]; ok {
				continue
			}
			node := upstreamNodeStatFromUsage(usage.UpstreamTag, "", 0, 0, 0, false, false, true, usage, total)
			node.Status = "removed"
			response.Unconfigured = append(response.Unconfigured, upstreamRemovedStat{GroupID: usage.GroupID, upstreamNodeStat: node})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeData(w, r, http.StatusOK, response)
}
