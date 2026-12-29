import { useMutation, useQuery } from '@tanstack/react-query';
import { useEffect, useState } from 'react';
import { apiRequest } from './client';

// RequestState 表示 Relay 请求的实时状态。
export type RequestState = 'running' | 'committed' | 'success' | 'failed' | 'canceled';

// RelayUsage 保存请求结束后确认的统一 Token 用量。
export interface RelayUsage {
    prompt_tokens: number;
    completion_tokens: number;
    total_tokens: number;
    prompt_tokens_details: {
        cached_tokens: number;
        write_cached_tokens?: number;
    } | null;
}

// RelayLogOverview 是请求状态流发送的完整进程内请求状态。
export interface RelayLogOverview {
    id: number;
    status: RequestState;
    started_at: string;
    duration: number;
    first_token_duration: number;
    stream_duration: number;
    response_duration: number;
    model: string;
    reasoning_effort: string;
    protocol: number;
    group_id: number;
    api_key_name: string;
    usage: RelayUsage;
    cost: number;
    output_chars: number;
    round: number;
    round_started_at: string;
    target_channel_key: string; // 本轮选中的渠道名称和 Key 名称, 以空格分隔。
    target_model: string;
    target_protocol: number;
    sending: boolean;
    channel_id?: number;
    channel_name?: string;
    channel_limit?: number;
    waiting_capacity?: boolean;
    route_reason?: 'manual' | 'failover' | 'balanced' | 'affinity' | 'recovery';
    route_history?: { round: number; channel: string; reason: 'timeout' | 'error' | 'interrupted' }[];
    error?: string;
}

// useClearLogs 清空已完成的内存日志。
export function useClearLogs() {
    return useMutation({
        mutationFn: () => apiRequest<null>('/api/v1/log/clear', { method: 'DELETE' }),
    });
}

// useStopRequest 按是否提供轮次参数, 中止单个轮次或整个请求。
export function useStopRequest() {
    return useMutation({
        mutationFn: ({ requestId, round }: { requestId: number; round?: number }) =>
            apiRequest<null>(`/api/v1/log/stop/${requestId}${round === undefined ? '' : `/${round}`}`, { method: 'POST' }),
    });
}

// useLogs 订阅进程内日志概览，并按 RequestID 更新同一条记录。
export function useLogs() {
    const [logs, setLogs] = useState<RelayLogOverview[]>([]);
    const [isLoading, setIsLoading] = useState(true);
    const [error, setError] = useState<Error | null>(null);

    useEffect(() => {
        const source = new EventSource('./api/v1/log/overview/stream', { withCredentials: true });

        source.onopen = () => {
            // 重连后服务端先发全量快照，丢弃断线期间可能已经结束的活动记录。
            setLogs([]);
            setError(null);
            setIsLoading(false);
        };
        source.addEventListener('log', (event) => {
            let next: RelayLogOverview;
            try {
                next = JSON.parse((event as MessageEvent<string>).data) as RelayLogOverview;
            } catch {
                setError(new Error('Invalid log update'));
                return;
            }
            setIsLoading(false);
            setError(null);
            // 列表始终按 ID 倒序: 命中已有记录时原地替换, 新记录插入到首个更小 ID 之前,
            // 由此避免每条更新重排整个列表, 并保留未变更记录的引用以跳过卡片重渲染。
            setLogs((current) => {
                const index = current.findIndex((item) => item.id === next.id);
                if (index >= 0) {
                    const updated = current.slice();
                    updated[index] = next;
                    return updated;
                }
                const position = current.findIndex((item) => item.id < next.id);
                if (position < 0) return [...current, next];
                return [...current.slice(0, position), next, ...current.slice(position)];
            });
        });
        source.onerror = () => {
            setIsLoading(false);
            setError(new Error('Log stream disconnected'));
        };

        return () => {
            source.close();
        };
    }, []);

    return { logs, isLoading, error };
}

// useLogRequestBody 在调用方启用时按需获取指定日志的请求体。
export function useLogRequestBody(id: number, startedAt: string, enabled: boolean) {
    return useQuery({
        queryKey: ['logs', id, startedAt, 'request-body'],
        queryFn: () => apiRequest<string>(`/api/v1/log/request-body/${id}`),
        enabled,
        staleTime: Infinity,
    });
}

// RoutingStatsRow 是按小时、分组、渠道、凭证和模型聚合后的路由统计行。
export interface RoutingStatsRow {
    hour: number;
    group_id: number;
    channel_id: number;
    channel_key_id: number;
    model_id: number;
    upstream_status: number;
    attempts: number;
    failures: number;
    retries: number;
    switches: number;
    after_switch: number;
    with_usage: number;
    input_tokens: number;
    cache_input: number;
    cached_tokens: number;
    write_tokens: number;
    switch_input: number;
    switch_cached: number;
    wait_ms: number;
    retry_ms: number;
    first_ms: number;
    first_count: number;
    duration_ms: number;
    requests: number;
    client_errors: number;
    auth_errors: number;
    rate_limits: number;
    timeouts: number;
    server_errors: number;
    other_errors: number;
    cost: number;
}

// RoutingStatsHealth 是单个渠道凭证的并发占用与冷却健康状态。
export interface RoutingStatsHealth {
    channel_key_id: number;
    channel_id: number;
    name: string;
    score: number;
    probing: boolean;
    active: number;
    limit: number;
    reason: string;
    until: number;
    failures: number;
}

// RoutingStatsResponse 是路由统计接口返回的聚合行与凭证健康列表。
export interface RoutingStatsResponse {
    models?: Record<number, string>;
    channels?: Record<number, string>;
    rows?: RoutingStatsRow[] | null;
    health?: RoutingStatsHealth[] | null;
}

// useRoutingStats 查询最近若干小时的路由聚合统计。
export function useRoutingStats(hours = 24) {
    const safeHours = Number.isFinite(hours) && hours >= 1 ? Math.floor(hours) : 24;
    return useQuery({
        queryKey: ['logs', 'routing-stats', safeHours],
        queryFn: () => apiRequest<RoutingStatsResponse>(`/api/v1/stats/routing?hours=${safeHours}`),
        staleTime: 15_000,
        refetchInterval: 30_000,
    });
}

// ConcurrencyStatsKey 是单个用户 API Key 的并发观测；不包含 Key 原值。
export interface ConcurrencyStatsKey {
    id: number;
    name: string;
    enabled: boolean;
    limit: number;
    active: number;
    peak: number;
    rejected: number;
}

// ConcurrencyStatsChannel 是单个渠道的并发占用与排队观测。
export interface ConcurrencyStatsChannel {
    id: number;
    name: string;
    enabled: boolean;
    limit: number;
    active: number;
    queued: number;
}

// ConcurrencyStatsResponse 是并发观测接口返回的用户 Key 与渠道列表。
export interface ConcurrencyStatsResponse {
    keys?: ConcurrencyStatsKey[] | null;
    channels?: ConcurrencyStatsChannel[] | null;
}

// useConcurrencyStats 每 3 秒查询最近若干小时的实时并发观测；组件卸载后轮询自动停止。
export function useConcurrencyStats(hours = 24) {
    const safeHours = Number.isFinite(hours) && hours >= 1 ? Math.min(Math.floor(hours), 720) : 24;
    return useQuery({
        queryKey: ['logs', 'concurrency-stats', safeHours],
        queryFn: ({ signal }) => apiRequest<ConcurrencyStatsResponse>(`/api/v1/stats/concurrency?hours=${safeHours}`, { signal }),
        staleTime: 10_000,
        retry: 1,
        refetchOnMount: 'always',
        refetchOnWindowFocus: true,
        refetchInterval: 3_000,
        refetchIntervalInBackground: false,
    });
}

// useLogResponseBody 在调用方启用时获取指定日志的最终响应体。
export function useLogResponseBody(id: number, startedAt: string, enabled: boolean) {
    return useQuery({
        queryKey: ['logs', id, startedAt, 'response-body'],
        queryFn: () => apiRequest<string>(`/api/v1/log/response-body/${id}`),
        enabled,
        staleTime: Infinity,
    });
}
