import { useMemo, useState, type ReactNode } from 'react';
import { Activity, AlertTriangle, Loader2, RefreshCw } from 'lucide-react';
import { useQueryClient } from '@tanstack/react-query';
import { useLocale } from 'use-intl';
import { useRoutingStats, type RoutingStatsHealth, type RoutingStatsRow } from '@/api/log';
import ConcurrencyPanel from './ConcurrencyPanel';

type Lang = 'en' | 'zh-CN' | 'zh-TW';

interface Messages {
    title: string;
    subtitle: string;
    refresh: string;
    loading: string;
    loadFailed: string;
    retry: string;
    range: string;
    range24h: string;
    range7d: string;
    range30d: string;
    overview: string;
    requests: string;
    attempts: string;
    cost: string;
    failures: string;
    failureRate: string;
    withUsage: string;
    cacheReadRatio: string;
    uncachedInput: string;
    noUsageData: string;
    retryRate: string;
    retries: string;
    keySwitches: string;
    switchRate: string;
    postSwitchCache: string;
    noSwitches: string;
    queueWaitAvg: string;
    backoffAvg: string;
    firstTokenAvg: string;
    durationAvg: string;
    total: string;
    peak: string;
    firstSamples: string;
    cachedShort: string;
    inputShort: string;
    writeShort: string;
    switchInputShort: string;
    switchCachedShort: string;
    costTrend: string;
    daily: string;
    weekly: string;
    noCostData: string;
    failureCategories: string;
    clientErrors: string;
    authErrors: string;
    rateLimits: string;
    timeouts: string;
    serverErrors: string;
    otherErrors: string;
    dimensions: string;
    model: string;
    channel: string;
    channelKey: string;
    firstToken: string;
    noRows: string;
    health: string;
    concurrency: string;
    cooldownUntil: string;
    healthy: string;
    cooling: string;
    probe: string;
    allKeys: string;
    noHealth: string;
}

// 路由统计面板的独立本地词典，不依赖全局消息文件。
const MESSAGES: Record<Lang, Messages> = {
    en: {
        title: 'Routing overview',
        subtitle: '30 days of hourly totals. Failures count attempts. Costs use reported usage. Cache ratios require cache details.',
        refresh: 'Refresh',
        loading: 'Loading routing statistics…',
        loadFailed: 'Unable to load routing statistics.',
        retry: 'Retry',
        range: 'Time range',
        range24h: '24h',
        range7d: '7d',
        range30d: '30d',
        overview: 'Overview',
        requests: 'Requests',
        attempts: 'Attempts',
        cost: 'Cost',
        failures: 'Failures',
        failureRate: 'Failure rate',
        withUsage: 'Attempts with usage',
        cacheReadRatio: 'Cache read ratio',
        uncachedInput: 'Uncached input',
        noUsageData: 'No cache details',
        retryRate: 'Retry rate',
        retries: 'Retries',
        keySwitches: 'Key switches',
        switchRate: 'Switch rate',
        postSwitchCache: 'Post-switch cache',
        noSwitches: 'No key switches',
        queueWaitAvg: 'Queue wait avg',
        backoffAvg: 'Backoff avg',
        firstTokenAvg: 'First token avg (e2e)',
        durationAvg: 'Duration avg',
        total: 'Total',
        peak: 'Peak',
        firstSamples: 'First-token samples',
        cachedShort: 'Cached',
        inputShort: 'Input',
        writeShort: 'Cache write',
        switchInputShort: 'Switched input',
        switchCachedShort: 'Switched cached',
        costTrend: 'Cost trend · failures in red',
        daily: 'Daily',
        weekly: 'Weekly',
        noCostData: 'No cost data for this range.',
        failureCategories: 'Failure categories',
        clientErrors: 'Client errors',
        authErrors: 'Auth errors',
        rateLimits: 'Rate limits',
        timeouts: 'Timeouts',
        serverErrors: 'Server errors',
        otherErrors: 'Other errors',
        dimensions: 'Dimensions',
        model: 'Model',
        channel: 'Channel',
        channelKey: 'Channel key',
        firstToken: 'First token',
        noRows: 'No routing statistics for this range.',
        health: 'Credential health',
        concurrency: 'Concurrency',
        cooldownUntil: 'Cooldown until',
        healthy: 'No cooldown',
        cooling: 'Cooling down',
        probe: 'Recovery check pending',
        allKeys: 'All keys',
        noHealth: 'No credential health data.',
    },
    'zh-CN': {
        title: '路由统计概览',
        subtitle: '每小时汇总，保留 30 天。失败按转发轮次计，费用按已报告用量估算，缓存占比只统计含缓存明细的输入。',
        refresh: '刷新',
        loading: '正在加载路由统计…',
        loadFailed: '无法加载路由统计。',
        retry: '重试',
        range: '时间范围',
        range24h: '24 小时',
        range7d: '7 天',
        range30d: '30 天',
        overview: '概览',
        requests: '请求数',
        attempts: '尝试次数',
        cost: '成本',
        failures: '失败数',
        failureRate: '失败率',
        withUsage: '含用量的轮次',
        cacheReadRatio: '缓存读占比',
        uncachedInput: '未缓存输入',
        noUsageData: '无缓存明细',
        retryRate: '重试率',
        retries: '重试次数',
        keySwitches: '换 Key 次数',
        switchRate: '换 Key 率',
        postSwitchCache: '换后缓存',
        noSwitches: '无换 Key',
        queueWaitAvg: '平均排队等待',
        backoffAvg: '平均退避',
        firstTokenAvg: '端到端首字平均',
        durationAvg: '平均端到端耗时',
        total: '总计',
        peak: '峰值',
        firstSamples: '首字样本数',
        cachedShort: '缓存',
        inputShort: '输入',
        writeShort: '缓存写入',
        switchInputShort: '换后输入',
        switchCachedShort: '换后缓存',
        costTrend: '成本趋势 · 下方红字为失败轮次',
        daily: '按日',
        weekly: '按周',
        noCostData: '该时间范围内暂无成本数据。',
        failureCategories: '失败类别',
        clientErrors: '客户端错误',
        authErrors: '认证错误',
        rateLimits: '限流',
        timeouts: '超时',
        serverErrors: '服务端错误',
        otherErrors: '其他错误',
        dimensions: '维度',
        model: '模型',
        channel: '渠道',
        channelKey: '凭证',
        firstToken: '首字耗时',
        noRows: '该时间范围内暂无路由统计。',
        health: '凭证健康',
        concurrency: '并发',
        cooldownUntil: '冷却至',
        healthy: '未冷却',
        cooling: '冷却中',
        probe: '等待短请求验证恢复',
        allKeys: '全部凭证',
        noHealth: '暂无凭证健康数据。',
    },
    'zh-TW': {
        title: '路由統計概覽',
        subtitle: '每小時彙總，保留 30 天。失敗按轉發輪次計，費用按已回報用量估算，快取佔比只計含快取明細的輸入。',
        refresh: '重新整理',
        loading: '正在載入路由統計…',
        loadFailed: '無法載入路由統計。',
        retry: '重試',
        range: '時間範圍',
        range24h: '24 小時',
        range7d: '7 天',
        range30d: '30 天',
        overview: '概覽',
        requests: '請求數',
        attempts: '嘗試次數',
        cost: '成本',
        failures: '失敗數',
        failureRate: '失敗率',
        withUsage: '含用量的輪次',
        cacheReadRatio: '快取讀佔比',
        uncachedInput: '未快取輸入',
        noUsageData: '無快取明細',
        retryRate: '重試率',
        retries: '重試次數',
        keySwitches: '換 Key 次數',
        switchRate: '換 Key 率',
        postSwitchCache: '換後快取',
        noSwitches: '無換 Key',
        queueWaitAvg: '平均排隊等待',
        backoffAvg: '平均退避',
        firstTokenAvg: '端到端首字平均',
        durationAvg: '平均端到端耗時',
        total: '總計',
        peak: '峰值',
        firstSamples: '首字樣本數',
        cachedShort: '快取',
        inputShort: '輸入',
        writeShort: '快取寫入',
        switchInputShort: '換後輸入',
        switchCachedShort: '換後快取',
        costTrend: '成本趨勢 · 下方紅字為失敗輪次',
        daily: '按日',
        weekly: '按週',
        noCostData: '此時間範圍內尚無成本資料。',
        failureCategories: '失敗類別',
        clientErrors: '用戶端錯誤',
        authErrors: '認證錯誤',
        rateLimits: '限流',
        timeouts: '逾時',
        serverErrors: '伺服器端錯誤',
        otherErrors: '其他錯誤',
        dimensions: '維度',
        model: '模型',
        channel: '渠道',
        channelKey: '憑證',
        firstToken: '首字耗時',
        noRows: '此時間範圍內尚無路由統計。',
        health: '憑證健康',
        concurrency: '並發',
        cooldownUntil: '冷卻至',
        healthy: '未冷卻',
        cooling: '冷卻中',
        probe: '等待短請求驗證恢復',
        allKeys: '全部憑證',
        noHealth: '尚無憑證健康資料。',
    },
};

const LOCALE_TAGS: Record<Lang, string> = {
    en: 'en',
    'zh-CN': 'zh-CN',
    'zh-TW': 'zh-TW',
};

function resolveLang(locale: string | null | undefined): Lang {
    const fallback = typeof navigator !== 'undefined' ? navigator.language : 'en';
    const raw = typeof locale === 'string' && locale.trim() !== '' ? locale : fallback;
    const value = raw.toLowerCase();
    if (value.startsWith('zh')) {
        return /(hant|tw|hk|mo)/.test(value) ? 'zh-TW' : 'zh-CN';
    }
    return 'en';
}

type DimensionKey = 'model' | 'channel' | 'channelKey';
type TrendGranularity = 'day' | 'week';
type RangeHours = 24 | 168 | 720;

interface Totals {
    attempts: number;
    failures: number;
    retries: number;
    switches: number;
    afterSwitch: number;
    withUsage: number;
    inputTokens: number;
    cacheInput: number;
    cachedTokens: number;
    writeTokens: number;
    switchInput: number;
    switchCached: number;
    waitMs: number;
    retryMs: number;
    firstMs: number;
    firstCount: number;
    durationMs: number;
    requests: number;
    clientErrors: number;
    authErrors: number;
    rateLimits: number;
    timeouts: number;
    serverErrors: number;
    otherErrors: number;
    cost: number;
}

interface DimensionBucket {
    id: number;
    totals: Totals;
}

interface CostBucket {
    key: number;
    start: Date;
    failures: number;
    cost: number;
    requests: number;
}

interface DerivedStats {
    hasRows: boolean;
    totals: Totals;
    dayTrend: CostBucket[];
    weekTrend: CostBucket[];
    dimensions: Record<DimensionKey, DimensionBucket[]>;
}

interface Formatters {
    int: Intl.NumberFormat;
    compact: Intl.NumberFormat;
    decimal: Intl.NumberFormat;
    percent: Intl.NumberFormat;
    cost: Intl.NumberFormat;
    date: Intl.DateTimeFormat;
    dateLong: Intl.DateTimeFormat;
    dateTime: Intl.DateTimeFormat;
}

function createFormatters(lang: Lang): Formatters {
    const tag = LOCALE_TAGS[lang];
    return {
        int: new Intl.NumberFormat(tag, { maximumFractionDigits: 0 }),
        compact: new Intl.NumberFormat(tag, { notation: 'compact', maximumFractionDigits: 1 }),
        decimal: new Intl.NumberFormat(tag, { maximumFractionDigits: 1 }),
        percent: new Intl.NumberFormat(tag, { style: 'percent', maximumFractionDigits: 1 }),
        cost: new Intl.NumberFormat(tag, { minimumFractionDigits: 2, maximumFractionDigits: 4 }),
        date: new Intl.DateTimeFormat(tag, { month: 'numeric', day: 'numeric' }),
        dateLong: new Intl.DateTimeFormat(tag, { weekday: 'short', year: 'numeric', month: 'short', day: 'numeric' }),
        dateTime: new Intl.DateTimeFormat(tag, { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }),
    };
}

function toNumber(value: unknown): number {
    if (typeof value === 'number') return Number.isFinite(value) ? value : 0;
    if (typeof value === 'string' && value.trim() !== '') {
        const parsed = Number(value);
        return Number.isFinite(parsed) ? parsed : 0;
    }
    return 0;
}

function emptyTotals(): Totals {
    return {
        attempts: 0,
        failures: 0,
        retries: 0,
        switches: 0,
        afterSwitch: 0,
        withUsage: 0,
        inputTokens: 0,
        cacheInput: 0,
        cachedTokens: 0,
        writeTokens: 0,
        switchInput: 0,
        switchCached: 0,
        waitMs: 0,
        retryMs: 0,
        firstMs: 0,
        firstCount: 0,
        durationMs: 0,
        requests: 0,
        clientErrors: 0,
        authErrors: 0,
        rateLimits: 0,
        timeouts: 0,
        serverErrors: 0,
        otherErrors: 0,
        cost: 0,
    };
}

function metricsFromRow(row: RoutingStatsRow): Totals {
    return {
        attempts: toNumber(row.attempts),
        failures: toNumber(row.failures),
        retries: toNumber(row.retries),
        switches: toNumber(row.switches),
        afterSwitch: toNumber(row.after_switch),
        withUsage: toNumber(row.with_usage),
        inputTokens: toNumber(row.input_tokens),
        cacheInput: toNumber(row.cache_input),
        cachedTokens: toNumber(row.cached_tokens),
        writeTokens: toNumber(row.write_tokens),
        switchInput: toNumber(row.switch_input),
        switchCached: toNumber(row.switch_cached),
        waitMs: toNumber(row.wait_ms),
        retryMs: toNumber(row.retry_ms),
        firstMs: toNumber(row.first_ms),
        firstCount: toNumber(row.first_count),
        durationMs: toNumber(row.duration_ms),
        requests: toNumber(row.requests),
        clientErrors: toNumber(row.client_errors),
        authErrors: toNumber(row.auth_errors),
        rateLimits: toNumber(row.rate_limits),
        timeouts: toNumber(row.timeouts),
        serverErrors: toNumber(row.server_errors),
        otherErrors: toNumber(row.other_errors),
        cost: toNumber(row.cost),
    };
}

function addTotals(target: Totals, source: Totals): void {
    target.attempts += source.attempts;
    target.failures += source.failures;
    target.retries += source.retries;
    target.switches += source.switches;
    target.afterSwitch += source.afterSwitch;
    target.withUsage += source.withUsage;
    target.inputTokens += source.inputTokens;
    target.cacheInput += source.cacheInput;
    target.cachedTokens += source.cachedTokens;
    target.writeTokens += source.writeTokens;
    target.switchInput += source.switchInput;
    target.switchCached += source.switchCached;
    target.waitMs += source.waitMs;
    target.retryMs += source.retryMs;
    target.firstMs += source.firstMs;
    target.firstCount += source.firstCount;
    target.durationMs += source.durationMs;
    target.requests += source.requests;
    target.clientErrors += source.clientErrors;
    target.authErrors += source.authErrors;
    target.rateLimits += source.rateLimits;
    target.timeouts += source.timeouts;
    target.serverErrors += source.serverErrors;
    target.otherErrors += source.otherErrors;
    target.cost += source.cost;
}

function startOfDay(date: Date): Date {
    return new Date(date.getFullYear(), date.getMonth(), date.getDate());
}

function startOfWeek(date: Date): Date {
    const start = startOfDay(date);
    const offset = (start.getDay() + 6) % 7;
    start.setDate(start.getDate() - offset);
    return start;
}

function addCostBucket(map: Map<number, CostBucket>, start: Date, cost: number, requests: number, failures: number): void {
    const key = start.getTime();
    let bucket = map.get(key);
    if (!bucket) {
        bucket = { key, start, cost: 0, requests: 0, failures: 0 };
        map.set(key, bucket);
    }
    bucket.cost += cost;
    bucket.requests += requests;
    bucket.failures += failures;
}

function sortCostBuckets(map: Map<number, CostBucket>): CostBucket[] {
    return [...map.values()].sort((a, b) => a.key - b.key);
}

function addToDimension(map: Map<number, DimensionBucket>, id: number, metrics: Totals): void {
    let bucket = map.get(id);
    if (!bucket) {
        bucket = { id, totals: emptyTotals() };
        map.set(id, bucket);
    }
    addTotals(bucket.totals, metrics);
}

function sortDimensions(map: Map<number, DimensionBucket>): DimensionBucket[] {
    return [...map.values()].sort(
        (a, b) => b.totals.requests - a.totals.requests || b.totals.cost - a.totals.cost || a.id - b.id,
    );
}

function deriveStats(rows: RoutingStatsRow[]): DerivedStats {
    const totals = emptyTotals();
    const model = new Map<number, DimensionBucket>();
    const channel = new Map<number, DimensionBucket>();
    const channelKey = new Map<number, DimensionBucket>();
    const day = new Map<number, CostBucket>();
    const week = new Map<number, CostBucket>();

    for (const row of rows) {
        if (!row || typeof row !== 'object') continue;
        const metrics = metricsFromRow(row);
        addTotals(totals, metrics);
        addToDimension(model, toNumber(row.model_id), metrics);
        addToDimension(channel, toNumber(row.channel_id), metrics);
        addToDimension(channelKey, toNumber(row.channel_key_id), metrics);

        const hourValue = typeof row.hour === 'number' ? row.hour : Number(row.hour);
        if (Number.isFinite(hourValue)) {
            const date = new Date(hourValue * 1000);
            if (!Number.isNaN(date.getTime())) {
                addCostBucket(day, startOfDay(date), metrics.cost, metrics.requests, metrics.failures);
                addCostBucket(week, startOfWeek(date), metrics.cost, metrics.requests, metrics.failures);
            }
        }
    }

    return {
        hasRows: rows.length > 0,
        totals,
        dayTrend: sortCostBuckets(day),
        weekTrend: sortCostBuckets(week),
        dimensions: {
            model: sortDimensions(model),
            channel: sortDimensions(channel),
            channelKey: sortDimensions(channelKey),
        },
    };
}

function ratio(numerator: number, denominator: number): number | null {
    return denominator > 0 ? numerator / denominator : null;
}

// 只有确实记录了 usage 且输入 Token 大于 0 时才能计算缓存命中占比，
// 否则返回 null 由界面显示为 “—”，避免把无 usage 的请求当成 0% 命中。
function cacheReadRatio(totals: Totals): number | null {
    if (totals.withUsage <= 0 || totals.cacheInput <= 0) return null;
    return totals.cachedTokens / totals.cacheInput;
}

function uncachedInput(totals: Totals): number | null {
    if (totals.cacheInput <= 0) return null;
    return Math.max(totals.cacheInput - totals.cachedTokens - totals.writeTokens, 0);
}

function postSwitchCacheRatio(totals: Totals): number | null {
    if (totals.withUsage <= 0 || totals.switchInput <= 0) return null;
    return totals.switchCached / totals.switchInput;
}

function formatInteger(value: number, fmt: Formatters): string {
    return fmt.int.format(value);
}

function formatTokens(value: number, fmt: Formatters): string {
    return Math.abs(value) >= 10_000 ? fmt.compact.format(value) : fmt.int.format(value);
}

function formatPercent(value: number | null, fmt: Formatters): string {
    if (value === null || !Number.isFinite(value)) return '—';
    return fmt.percent.format(value);
}

function formatCost(value: number, fmt: Formatters): string {
    if (!Number.isFinite(value)) return '—';
    if (value !== 0 && Math.abs(value) < 0.0001) return '<$0.0001';
    return `$${fmt.cost.format(value)}`;
}

function formatMs(value: number | null, fmt: Formatters): string {
    if (value === null || !Number.isFinite(value)) return '—';
    if (value > 0 && value < 1) return '<1 ms';
    if (Math.abs(value) >= 1000) return `${fmt.decimal.format(value / 1000)} s`;
    return `${Math.round(value)} ms`;
}

function localizeReason(raw: string, text: Messages): string {
    const value = raw.trim();
    if (!value) return text.cooling;
    const lower = value.toLowerCase();
    if (/(rate|limit|429|quota)/.test(lower)) return text.rateLimits;
    if (/(timeout|timed out|deadline)/.test(lower)) return text.timeouts;
    if (/(auth|unauthor|forbidden|invalid.?key|401|403)/.test(lower)) return text.authErrors;
    if (/(client|bad.?request|400|404)/.test(lower)) return text.clientErrors;
    if (/(server|5\d\d|unavailable|overload)/.test(lower)) return text.serverErrors;
    if (/(cool|circuit|failure|ban|disabled)/.test(lower)) return text.cooling;
    return value;
}

function isCooling(item: RoutingStatsHealth, nowMs: number): boolean {
    const until = toNumber(item.until);
    if (until <= 0) return false;
    const untilMs = until * 1000;
    if (!Number.isFinite(untilMs)) return false;
    const date = new Date(untilMs);
    return item.probing || !!item.reason || (!Number.isNaN(date.getTime()) && untilMs > nowMs);
}

function Segmented<T extends string | number>({
    value,
    options,
    onChange,
    label,
}: {
    value: T;
    options: readonly { value: T; label: string }[];
    onChange: (value: T) => void;
    label: string;
}) {
    return (
        <div role="group" aria-label={label} className="flex max-w-full flex-wrap rounded-xl bg-muted p-1 text-xs sm:text-sm">
            {options.map((option) => (
                <button
                    key={String(option.value)}
                    type="button"
                    aria-pressed={option.value === value}
                    className="whitespace-nowrap rounded-lg px-2.5 py-1.5 text-muted-foreground transition-colors aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-sm"
                    onClick={() => onChange(option.value)}
                >
                    {option.label}
                </button>
            ))}
        </div>
    );
}

function Panel({
    title,
    action,
    className = '',
    children,
}: {
    title: string;
    action?: ReactNode;
    className?: string;
    children: ReactNode;
}) {
    return (
        <section className={`min-w-0 rounded-xl border border-border bg-background p-3 sm:p-4 ${className}`}>
            <div className="mb-3 flex flex-wrap items-center justify-between gap-2">
                <h3 className="text-sm font-medium text-foreground">{title}</h3>
                {action}
            </div>
            {children}
        </section>
    );
}

function MetricCard({ label, value, hint }: { label: string; value: string; hint: string }) {
    return (
        <div className="flex min-w-0 flex-col gap-1 rounded-xl border border-border bg-background p-3">
            <div className="break-words text-xs text-muted-foreground">{label}</div>
            <div className="break-words text-lg font-semibold leading-tight tabular-nums text-foreground sm:text-xl">{value}</div>
            <div className="break-words text-xs leading-snug text-muted-foreground">{hint}</div>
        </div>
    );
}

function CostTrendChart({ buckets, text, fmt }: { buckets: CostBucket[]; text: Messages; fmt: Formatters }) {
    if (!buckets.length) {
        return <p className="py-8 text-center text-sm text-muted-foreground">{text.noCostData}</p>;
    }

    let maxCost = 0;
    let totalCost = 0;
    for (const bucket of buckets) {
        totalCost += bucket.cost;
        if (bucket.cost > maxCost) maxCost = bucket.cost;
    }

    return (
        <>
            <div className="mb-3 flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 text-xs text-muted-foreground">
                <span>
                    {text.total}: <span className="font-medium tabular-nums text-foreground">{formatCost(totalCost, fmt)}</span>
                </span>
                <span>
                    {text.peak}: <span className="font-medium tabular-nums text-foreground">{formatCost(maxCost, fmt)}</span>
                </span>
            </div>
            <div className="overflow-x-auto">
                <div className="flex min-w-full items-stretch gap-1.5" role="list" aria-label={text.costTrend}>
                    {buckets.map((bucket) => {
                        const height = maxCost > 0 && bucket.cost > 0 ? Math.min(Math.max((bucket.cost / maxCost) * 100, 2), 100) : 0;
                        const shortLabel = fmt.date.format(bucket.start);
                        const longLabel = fmt.dateLong.format(bucket.start);
                        const costLabel = formatCost(bucket.cost, fmt);
                        return (
                            <div
                                key={bucket.key}
                                role="listitem"
                                aria-label={`${longLabel}: ${costLabel}`}
                                title={`${longLabel} · ${costLabel} · ${text.requests}: ${formatInteger(bucket.requests, fmt)}`}
                                className="flex min-w-[32px] flex-1 flex-col items-center gap-1"
                            >
                                <div className="flex h-28 w-full items-end justify-center border-b border-border sm:h-36">
                                    <div className="w-full max-w-10 rounded-t bg-primary" style={{ height: `${height}%` }} />
                                </div>
                                <span className="whitespace-nowrap text-[10px] leading-none tabular-nums text-muted-foreground">{shortLabel}</span>
                                    <span className="text-[10px] tabular-nums text-destructive" title={text.failures}>{bucket.failures}</span>
                            </div>
                        );
                    })}
                </div>
            </div>
        </>
    );
}

function FailureBreakdown({ totals, text, fmt }: { totals: Totals; text: Messages; fmt: Formatters }) {
    const items = [
        { key: 'client', label: text.clientErrors, value: totals.clientErrors },
        { key: 'auth', label: text.authErrors, value: totals.authErrors },
        { key: 'rate', label: text.rateLimits, value: totals.rateLimits },
        { key: 'timeout', label: text.timeouts, value: totals.timeouts },
        { key: 'server', label: text.serverErrors, value: totals.serverErrors },
        { key: 'other', label: text.otherErrors, value: totals.otherErrors },
    ];
    const categoryTotal = items.reduce((sum, item) => sum + Math.max(item.value, 0), 0);
    const denominator = totals.failures > 0 ? totals.failures : categoryTotal;
    const scale = Math.max(totals.failures, categoryTotal, 1);

    return (
        <div className="flex flex-col gap-2.5">
            {items.map((item) => {
                const value = Math.max(item.value, 0);
                const share = denominator > 0 ? value / denominator : null;
                const width = Math.min(value / scale, 1) * 100;
                return (
                    <div key={item.key} className="min-w-0">
                        <div className="flex items-baseline justify-between gap-3 text-xs sm:text-sm">
                            <span className="min-w-0 break-words text-foreground">{item.label}</span>
                            <span className="shrink-0 whitespace-nowrap tabular-nums text-muted-foreground">
                                <span className="font-medium text-foreground">{formatInteger(item.value, fmt)}</span>
                                <span className="ml-2 inline-block w-12 text-right">{formatPercent(share, fmt)}</span>
                            </span>
                        </div>
                        <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-muted">
                            <div className="h-full rounded-full bg-destructive" style={{ width: `${width}%` }} />
                        </div>
                    </div>
                );
            })}
        </div>
    );
}

function dimensionLabel(dimension: DimensionKey, text: Messages): string {
    if (dimension === 'model') return text.model;
    if (dimension === 'channel') return text.channel;
    return text.channelKey;
}

function DimensionTable({
    names,
    items,
    dimension,
    text,
    fmt,
}: {
    names?: Record<number, string>;
    items: DimensionBucket[];
    dimension: DimensionKey;
    text: Messages;
    fmt: Formatters;
}) {
    if (!items.length) {
        return <p className="py-6 text-center text-sm text-muted-foreground">{text.noRows}</p>;
    }

    return (
        <div className="max-h-96 overflow-auto">
            <table className="w-full min-w-[680px] border-separate border-spacing-0 text-left text-sm">
                <thead>
                    <tr>
                        <th scope="col" className="sticky top-0 z-10 border-b border-border bg-background pb-2 pr-3 font-medium text-muted-foreground">
                            {dimensionLabel(dimension, text)}
                        </th>
                        <th scope="col" className="sticky top-0 z-10 border-b border-border bg-background pb-2 pr-3 text-right font-medium text-muted-foreground">
                            {text.attempts}
                        </th>
                        <th scope="col" className="sticky top-0 z-10 border-b border-border bg-background pb-2 pr-3 text-right font-medium text-muted-foreground">
                            {text.cost}
                        </th>
                        <th scope="col" className="sticky top-0 z-10 border-b border-border bg-background pb-2 pr-3 text-right font-medium text-muted-foreground">
                            {text.failures}
                        </th>
                        <th scope="col" className="sticky top-0 z-10 border-b border-border bg-background pb-2 pr-3 text-right font-medium text-muted-foreground">
                            {text.retryRate}
                        </th>
                        <th scope="col" className="sticky top-0 z-10 border-b border-border bg-background pb-2 pr-3 text-right font-medium text-muted-foreground">
                            {text.cacheReadRatio}
                        </th>
                        <th scope="col" className="sticky top-0 z-10 border-b border-border bg-background pb-2 text-right font-medium text-muted-foreground">
                            {text.firstToken}
                        </th>
                    </tr>
                </thead>
                <tbody>
                    {items.map((item) => (
                        <tr key={item.id}>
                            <th scope="row" className="whitespace-nowrap border-b border-border py-2 pr-3 font-medium tabular-nums text-foreground">
                                {names?.[item.id]} #{item.id}
                            </th>
                            <td className="whitespace-nowrap border-b border-border py-2 pr-3 text-right tabular-nums text-foreground">
                                {formatInteger(item.totals.attempts, fmt)}
                            </td>
                            <td className="whitespace-nowrap border-b border-border py-2 pr-3 text-right tabular-nums text-foreground">
                                {formatCost(item.totals.cost, fmt)}
                            </td>
                            <td className="whitespace-nowrap border-b border-border py-2 pr-3 text-right tabular-nums text-foreground">
                                {formatInteger(item.totals.failures, fmt)}
                            </td>
                            <td className="whitespace-nowrap border-b border-border py-2 pr-3 text-right tabular-nums text-muted-foreground">
                                {formatPercent(ratio(item.totals.retries, item.totals.attempts), fmt)}
                            </td>
                            <td className="whitespace-nowrap border-b border-border py-2 pr-3 text-right tabular-nums text-muted-foreground">
                                {formatPercent(cacheReadRatio(item.totals), fmt)}
                            </td>
                            <td className="whitespace-nowrap border-b border-border py-2 text-right tabular-nums text-muted-foreground">
                                {formatMs(ratio(item.totals.firstMs, item.totals.firstCount), fmt)}
                            </td>
                        </tr>
                    ))}
                </tbody>
            </table>
        </div>
    );
}

function HealthList({
    items,
    nowMs,
    text,
    fmt,
}: {
    items: RoutingStatsHealth[];
    nowMs: number;
    text: Messages;
    fmt: Formatters;
}) {
    if (!items.length) {
        return <p className="py-2 text-sm text-muted-foreground">{text.noHealth}</p>;
    }

    const sorted = [...items].sort((a, b) => {
        const coolingA = isCooling(a, nowMs);
        const coolingB = isCooling(b, nowMs);
        if (coolingA !== coolingB) return coolingA ? -1 : 1;
        const failures = toNumber(b.failures) - toNumber(a.failures);
        if (failures !== 0) return failures;
        return toNumber(a.channel_key_id) - toNumber(b.channel_key_id);
    });

    return (
        <ul className="grid gap-2 md:grid-cols-2">
            {sorted.map((item, index) => {
                const keyId = toNumber(item.channel_key_id);
                const active = Math.max(toNumber(item.active), 0);
                const limit = toNumber(item.limit);
                const failures = toNumber(item.failures);
                const untilSeconds = toNumber(item.until);
                const untilMs = untilSeconds > 0 ? untilSeconds * 1000 : 0;
                const untilDate = untilMs > 0 ? new Date(untilMs) : null;
                const hasValidUntil = untilDate !== null && !Number.isNaN(untilDate.getTime());
                const cooling = isCooling(item, nowMs);
                const reason = typeof item.reason === 'string' ? item.reason.trim() : '';
                const statusText = cooling ? (reason !== '' ? localizeReason(reason, text) : text.cooling) : text.healthy;
                const limitLabel = limit > 0 ? formatInteger(limit, fmt) : '∞';
                const percent = limit > 0 ? Math.min(active / limit, 1) * 100 : 0;

                return (
                    <li key={`${keyId}-${index}`} className="min-w-0 rounded-lg bg-muted p-3">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex min-w-0 items-center gap-2">
                                <span
                                    className={`size-2 shrink-0 rounded-full ${cooling ? 'bg-destructive' : 'bg-primary'}`}
                                    aria-hidden="true"
                                />
                                <span className="break-words text-sm font-medium text-foreground">
                                    {item.name || text.channelKey} #{keyId} · {text.channel} #{item.channel_id} · {item.score >= 0 ? item.score + '/100' : '—'}
                                </span>
                            </div>
                            <span className="shrink-0 text-xs tabular-nums text-muted-foreground">
                                {text.failures}:{' '}
                                <span className="font-medium text-foreground">{formatInteger(failures, fmt)}</span>
                            </span>
                        </div>
                        <div className="mt-2.5 grid gap-2 sm:grid-cols-2">
                            <div className="min-w-0">
                                <div className="flex items-baseline justify-between gap-2 text-xs">
                                    <span className="text-muted-foreground">{text.concurrency}</span>
                                    <span className="font-medium tabular-nums text-foreground">
                                        {formatInteger(active, fmt)} / {limitLabel}
                                    </span>
                                </div>
                                <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-background" aria-hidden="true">
                                    <div className="h-full rounded-full bg-primary" style={{ width: `${percent}%` }} />
                                </div>
                            </div>
                            <div className="min-w-0 text-xs">
                                {cooling && untilDate ? (
                                    <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5">
                                        <span className="break-words font-medium text-destructive">{statusText}</span>
                                        <span className="text-muted-foreground">
                                            {hasValidUntil && untilMs > nowMs ? text.cooldownUntil + ' ' + fmt.dateTime.format(untilDate) : text.probe}
                                        </span>
                                    </div>
                                ) : (
                                    <div className="text-muted-foreground">{text.healthy}</div>
                                )}
                            </div>
                        </div>
                    </li>
                );
            })}
        </ul>
    );
}

// RoutingStats 展示路由聚合计数、成本趋势、维度分布、失败类别与凭证健康。
export function RoutingStats() {
    const locale = useLocale();
    const queryClient = useQueryClient();
    const lang = resolveLang(locale);
    const text = MESSAGES[lang];
    const fmt = useMemo(() => createFormatters(lang), [lang]);
    const [hours, setHours] = useState<RangeHours>(24);
    const [trend, setTrend] = useState<TrendGranularity>('day');
    const [dimension, setDimension] = useState<DimensionKey>('model');
    const { data, isLoading, isError, isFetching, refetch, dataUpdatedAt } = useRoutingStats(hours);

    const [filter, setFilter] = useState(0);
    const keys = useMemo(() => {
        const names = new Map<number, string>();
        for (const item of data?.health ?? []) names.set(item.channel_key_id, item.name);
        for (const row of data?.rows ?? []) {
            if (row.channel_key_id && !names.has(row.channel_key_id)) names.set(row.channel_key_id, '');
        }
        return [...names.entries()].sort(([a], [b]) => a - b);
    }, [data]);
    const rows = useMemo(() => (data?.rows ?? []).filter(row => !filter || row.channel_key_id === filter), [data, filter]);
    const health = useMemo(() => (data?.health ?? []).filter(key => !filter || key.channel_key_id === filter), [data, filter]);
    const statuses = useMemo(() => {
        const counts = new Map<number, number>();
        for (const r of rows) {
            if (r.upstream_status >= 400) counts.set(r.upstream_status, (counts.get(r.upstream_status) ?? 0) + r.failures);
        }
        return [...counts].sort((a, b) => b[1] - a[1]);
    }, [rows]);
    const derived = useMemo(() => deriveStats(rows), [rows]);

    const total = derived.totals;
    const noUsage = total.cacheInput <= 0;
    const cacheRatio = cacheReadRatio(total);
    const uncached = uncachedInput(total);
    const switchCacheRatio = postSwitchCacheRatio(total);
    const switchCacheHint =
        total.withUsage > 0 && total.switchInput > 0
            ? `${text.switchCachedShort}: ${formatInteger(total.switchCached, fmt)} / ${text.switchInputShort}: ${formatInteger(total.switchInput, fmt)}`
            : total.switches > 0
              ? text.noUsageData
              : text.noSwitches;
    const retryRate = ratio(total.retries, total.attempts);
    const switchRate = ratio(total.switches, total.attempts);
    const failureRate = ratio(total.failures, total.attempts);
    const avgWait = ratio(total.waitMs, total.requests);
    const avgBackoff = ratio(total.retryMs, total.requests);
    const avgFirstToken = ratio(total.firstMs, total.firstCount);
    const avgDuration = ratio(total.durationMs, total.requests);
    const buckets = trend === 'day' ? derived.dayTrend : derived.weekTrend;
    const dimensionItems = derived.dimensions[dimension];
    const nowMs = dataUpdatedAt;
    const coolingCount = health.filter((item) => isCooling(item, nowMs)).length;

    const rangeOptions: readonly { value: RangeHours; label: string }[] = [
        { value: 24, label: text.range24h },
        { value: 168, label: text.range7d },
        { value: 720, label: text.range30d },
    ];
    const trendOptions: readonly { value: TrendGranularity; label: string }[] = [
        { value: 'day', label: text.daily },
        { value: 'week', label: text.weekly },
    ];
    const dimensionOptions: readonly { value: DimensionKey; label: string }[] = [
        { value: 'model', label: text.model },
        { value: 'channel', label: text.channel },
        { value: 'channelKey', label: text.channelKey },
    ];

    return (
        <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-x-hidden overflow-y-auto pb-1">
            <div className="flex flex-wrap items-start justify-between gap-3">
                <div className="min-w-0">
                    <h2 className="text-base font-semibold text-foreground">{text.title}</h2>
                    <p className="mt-0.5 text-xs text-muted-foreground">{text.subtitle}</p>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                    <select aria-label={text.channelKey} value={filter} onChange={e => setFilter(Number(e.target.value))}
                        className="h-9 max-w-56 rounded-lg border bg-background px-2 text-sm">
                        <option value={0}>{text.allKeys}</option>
                        {keys.map(([id, name]) => <option key={id} value={id}>#{id} {name}</option>)}
                    </select>
                    <Segmented value={hours} options={rangeOptions} onChange={setHours} label={text.range} />
                    <button
                        type="button"
                        onClick={() => {
                            void refetch();
                            void queryClient.refetchQueries({ queryKey: ['logs', 'concurrency-stats', hours], type: 'active' });
                        }}
                        disabled={isFetching}
                        className="inline-flex items-center gap-1.5 rounded-lg border border-border bg-background px-2.5 py-1.5 text-xs text-muted-foreground transition-colors hover:bg-muted hover:text-foreground disabled:cursor-not-allowed disabled:opacity-60"
                    >
                        <RefreshCw className={isFetching ? 'size-3.5 animate-spin' : 'size-3.5'} aria-hidden="true" />
                        {text.refresh}
                    </button>
                </div>
            </div>
            {/* 并发面板独立于上方凭证筛选和路由统计的加载状态，仅跟随时段选择。 */}
            <ConcurrencyPanel hours={hours} />
            {isLoading && !data ? (
                <div
                    role="status"
                    className="flex items-center justify-center gap-2 rounded-xl border border-dashed border-border px-4 py-12 text-sm text-muted-foreground"
                >
                    <Loader2 className="size-5 animate-spin" aria-hidden="true" />
                    {text.loading}
                </div>
            ) : isError && !data ? (
                <div
                    role="alert"
                    className="flex flex-col items-center gap-3 rounded-xl border border-dashed border-border px-4 py-12 text-center text-sm text-muted-foreground"
                >
                    <AlertTriangle className="size-6 text-destructive" aria-hidden="true" />
                    <span>{text.loadFailed}</span>
                    <button
                        type="button"
                        onClick={() => {
                            void refetch();
                        }}
                        disabled={isFetching}
                        className="rounded-lg border border-border bg-background px-3 py-1.5 text-xs text-foreground transition-colors hover:bg-muted disabled:opacity-60"
                    >
                        {text.retry}
                    </button>
                </div>
            ) : (
                <>
                    {isError && (
                        <div role="alert" className="flex flex-wrap items-center justify-between gap-2 rounded-xl bg-muted px-3 py-2 text-xs">
                            <span className="flex items-center gap-1.5 text-destructive">
                                <AlertTriangle className="size-4 shrink-0" aria-hidden="true" />
                                {text.loadFailed}
                            </span>
                            <button
                                type="button"
                                onClick={() => {
                                    void refetch();
                                }}
                                disabled={isFetching}
                                className="rounded-lg border border-border bg-background px-2.5 py-1 text-xs text-foreground transition-colors hover:bg-muted disabled:opacity-60"
                            >
                                {text.retry}
                            </button>
                        </div>
                    )}
                    {derived.hasRows ? (
                        <>
                            <section className="min-w-0">
                                <h3 className="mb-2 text-sm font-medium text-foreground">{text.overview}</h3>
                                <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-6">
                                    <MetricCard
                                        label={text.requests}
                                        value={formatInteger(total.requests, fmt)}
                                        hint={`${text.attempts}: ${formatInteger(total.attempts, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.cost}
                                        value={formatCost(total.cost, fmt)}
                                        hint={`${text.withUsage}: ${formatInteger(total.withUsage, fmt)} / ${formatInteger(total.attempts, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.failures}
                                        value={formatInteger(total.failures, fmt)}
                                        hint={`${text.failureRate}: ${formatPercent(failureRate, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.cacheReadRatio}
                                        value={formatPercent(cacheRatio, fmt)}
                                        hint={
                                            noUsage
                                                ? text.noUsageData
                                                : `${text.cachedShort}: ${formatInteger(total.cachedTokens, fmt)} / ${text.inputShort}: ${formatInteger(total.cacheInput, fmt)}`
                                        }
                                    />
                                    <MetricCard
                                        label={text.uncachedInput}
                                        value={uncached === null ? '—' : formatTokens(uncached, fmt)}
                                        hint={noUsage ? text.noUsageData : `${text.writeShort}: ${formatInteger(total.writeTokens, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.retryRate}
                                        value={formatPercent(retryRate, fmt)}
                                        hint={`${text.retries}: ${formatInteger(total.retries, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.keySwitches}
                                        value={formatInteger(total.switches, fmt)}
                                        hint={`${text.switchRate}: ${formatPercent(switchRate, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.postSwitchCache}
                                        value={formatPercent(switchCacheRatio, fmt)}
                                        hint={switchCacheHint}
                                    />
                                    <MetricCard
                                        label={text.queueWaitAvg}
                                        value={formatMs(avgWait, fmt)}
                                        hint={`${text.total}: ${formatMs(total.waitMs, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.backoffAvg}
                                        value={formatMs(avgBackoff, fmt)}
                                        hint={`${text.total}: ${formatMs(total.retryMs, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.firstTokenAvg}
                                        value={formatMs(avgFirstToken, fmt)}
                                        hint={`${text.firstSamples}: ${formatInteger(total.firstCount, fmt)}`}
                                    />
                                    <MetricCard
                                        label={text.durationAvg}
                                        value={formatMs(avgDuration, fmt)}
                                        hint={`${text.total}: ${formatMs(total.durationMs, fmt)}`}
                                    />
                                </div>
                            </section>
                            <div className="grid min-w-0 gap-3 lg:grid-cols-5">
                                <Panel
                                    className="lg:col-span-3"
                                    title={text.costTrend}
                                    action={
                                        <Segmented
                                            value={trend}
                                            options={trendOptions}
                                            onChange={setTrend}
                                            label={text.costTrend}
                                        />
                                    }
                                >
                                    <CostTrendChart buckets={buckets} text={text} fmt={fmt} />
                                </Panel>
                                <Panel
                                    className="lg:col-span-2"
                                    title={text.failureCategories}
                                    action={
                                        <span className="text-xs tabular-nums text-muted-foreground">
                                            {text.failures}:{' '}
                                            <span className="font-medium text-foreground">{formatInteger(total.failures, fmt)}</span>
                                        </span>
                                    }
                                >
                                    <FailureBreakdown totals={total} text={text} fmt={fmt} />
                                    <div className="mt-3 flex flex-wrap gap-2">
                                        {statuses.map(([code, count]) => (
                                            <span className="rounded-md bg-muted px-2 py-1 text-xs tabular-nums" key={code}>
                                                HTTP {code} · {formatInteger(count, fmt)}
                                            </span>
                                        ))}
                                    </div>
                                </Panel>
                            </div>
                            <Panel
                                title={text.dimensions}
                                action={
                                    <Segmented
                                        value={dimension}
                                        options={dimensionOptions}
                                        onChange={setDimension}
                                        label={text.dimensions}
                                    />
                                }
                            >
                                <DimensionTable names={dimension === 'channel' ? data?.channels : dimension === 'model' ? data?.models : Object.fromEntries(health.map(h => [h.channel_key_id, h.name]))} items={dimensionItems} dimension={dimension} text={text} fmt={fmt} />
                            </Panel>
                        </>
                    ) : (
                        <div className="flex flex-col items-center justify-center gap-2 rounded-xl border border-dashed border-border px-4 py-10 text-center text-sm text-muted-foreground">
                            <Activity className="size-6" aria-hidden="true" />
                            <span>{text.noRows}</span>
                        </div>
                    )}
                    <Panel
                        title={text.health}
                        action={
                            coolingCount > 0 ? (
                                <span className="rounded-full border border-border px-2 py-0.5 text-[11px] tabular-nums text-destructive">
                                    {text.cooling}: {formatInteger(coolingCount, fmt)}
                                </span>
                            ) : undefined
                        }
                    >
                        <HealthList items={health} nowMs={nowMs} text={text} fmt={fmt} />
                    </Panel>
                </>
            )}
        </div>
    );
}

export default RoutingStats;
