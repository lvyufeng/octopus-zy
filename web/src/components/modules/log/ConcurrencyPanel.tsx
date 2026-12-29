import { useMemo, useState } from 'react';
import { AlertTriangle, Loader2, Search } from 'lucide-react';
import { useLocale } from 'use-intl';
import {
    useConcurrencyStats,
    type ConcurrencyStatsChannel,
    type ConcurrencyStatsKey,
} from '@/api/log';

type Lang = 'en' | 'zh-CN' | 'zh-TW';

interface Messages {
    title: string;
    subtitle: string;
    note: string;
    active: string;
    search: string;
    noMatch: string;
    loading: string;
    loadFailed: string;
    refreshFailed: string;
    stale: string;
    updated: string;
    retry: string;
    userKeys: string;
    channels: string;
    userKey: string;
    channel: string;
    currentLimit: string;
    peak: string;
    rejected: string;
    queued: string;
    unlimited: string;
    disabled: string;
    totalQueued: string;
    noKeys: string;
    noChannels: string;
}

// 并发面板的独立本地词典，不依赖全局消息文件。
const MESSAGES: Record<Lang, Messages> = {
    en: {
        title: 'Concurrency & queues',
        subtitle:
            'All user keys and channels · Updates every 3 seconds · Independent of the upstream credential filter',
        note: 'Peak and rejections cover the selected range. Only local user key limits count as rejections. Queues include waits for upstream credential capacity.',
        active: 'In flight', search: 'Name or ID', noMatch: 'No matches',
        loading: 'Loading concurrency…',
        loadFailed: 'Unable to load concurrency.',
        refreshFailed: 'Refresh failed. Showing the last successful data.',
        stale: 'Data may be out of date',
        updated: 'Updated',
        retry: 'Retry',
        userKeys: 'User keys',
        channels: 'Channels',
        userKey: 'User key',
        channel: 'Channel',
        currentLimit: 'Current / Limit',
        peak: 'Peak in range',
        rejected: 'Rejected',
        queued: 'Queued',
        unlimited: 'Unlimited',
        disabled: 'Disabled',
        totalQueued: 'Total queued',
        noKeys: 'No user-key concurrency data.',
        noChannels: 'No channel concurrency data.',
    },
    'zh-CN': {
        title: '并发与排队',
        subtitle: '全局数据 · 每 3 秒刷新 · 不受上方凭据筛选影响',
        note: '峰值和限流次数按所选时段统计。限流只计用户 Key 并发超限。排队包含等待渠道和上游凭据名额的请求。',
        active: '当前并发', search: '按名称或 ID 查找', noMatch: '没有匹配项',
        loading: '正在加载并发状态…',
        loadFailed: '无法加载并发状态。',
        refreshFailed: '刷新失败，当前显示上次成功的数据。',
        stale: '数据可能已过期',
        updated: '更新于',
        retry: '重试',
        userKeys: '用户 Key',
        channels: '渠道',
        userKey: '用户 Key',
        channel: '渠道',
        currentLimit: '当前 / 限额',
        peak: '时段峰值',
        rejected: '限流次数',
        queued: '排队数',
        unlimited: '不限',
        disabled: '已停用',
        totalQueued: '排队中',
        noKeys: '暂无用户 Key 并发数据。',
        noChannels: '暂无渠道并发数据。',
    },
    'zh-TW': {
        title: '並發與排隊',
        subtitle: '全域資料 · 每 3 秒更新 · 不受上方憑證篩選影響',
        note: '峰值和限流次數依所選時段統計。限流僅計使用者 Key 並發超限。排隊包含等候渠道及上游憑證名額的請求。',
        active: '目前並發', search: '按名稱或 ID 查詢', noMatch: '沒有符合的項目',
        loading: '正在載入並發狀態…',
        loadFailed: '無法載入並發狀態。',
        refreshFailed: '重新整理失敗，目前顯示上次成功的資料。',
        stale: '資料可能已過期',
        updated: '更新於',
        retry: '重試',
        userKeys: '使用者 Key',
        channels: '渠道',
        userKey: '使用者 Key',
        channel: '渠道',
        currentLimit: '目前 / 限額',
        peak: '時段峰值',
        rejected: '限流次數',
        queued: '排隊數',
        unlimited: '不限',
        disabled: '已停用',
        totalQueued: '排隊中',
        noKeys: '尚無使用者 Key 並發資料。',
        noChannels: '尚無渠道並發資料。',
    },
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

type Load = ConcurrencyStatsKey | ConcurrencyStatsChannel;

function full(row: Load) {
    return row.limit > 0 && row.active >= row.limit;
}

function byLoad(a: Load, b: Load) {
    return Number(full(b)) - Number(full(a)) || b.active - a.active;
}

function byID(a: Load, b: Load) {
    return Number(b.enabled) - Number(a.enabled) || Number(b.limit > 0) - Number(a.limit > 0) || a.id - b.id;
}

function LoadTable({ rows, keys, text, fmt, search }: {
    rows: Load[];
    keys: boolean;
    text: Messages;
    fmt: Intl.NumberFormat;
    search: string;
}) {
    const label = keys ? text.userKeys : text.channels;
    const columns = keys ? [text.userKey, text.currentLimit, text.peak, text.rejected] : [text.channel, text.currentLimit, text.queued];
    const shown = search ? rows.filter(row => `${row.name} #${row.id}`.toLowerCase().includes(search)) : rows;
    return (
        <div className="min-w-0">
            <h4 className="mb-2 text-sm font-medium">
                {label} <span className="ml-1 text-xs tabular-nums text-muted-foreground">{fmt.format(shown.length)}</span>
            </h4>
            <div className="max-h-64 overflow-auto rounded-lg border border-border">
                {shown.length === 0 ? (
                    <p className="py-5 text-center text-xs text-muted-foreground">
                        {search ? text.noMatch : keys ? text.noKeys : text.noChannels}
                    </p>
                ) : (
                    <table aria-label={label} className="w-full border-separate border-spacing-0 text-right text-xs tabular-nums">
                        <thead className="sticky top-0 z-10 bg-muted text-muted-foreground">
                            <tr>{columns.map(col => (
                                <th key={col} scope="col" className="px-1 py-2 font-medium first:pl-2 first:text-left last:pr-2 sm:px-3">{col}</th>
                            ))}</tr>
                        </thead>
                        <tbody>{shown.map(row => {
                            const alert = 'queued' in row ? row.queued : row.rejected;
                            const name = row.name || (keys ? text.userKey : text.channel);
                            return (
                                <tr key={row.id} className="even:bg-muted/25 hover:bg-muted/50">
                                    <th scope="row" className="max-w-24 px-2 py-2 text-left font-normal sm:max-w-40 sm:px-3">
                                        <div className="flex flex-wrap items-center gap-x-1">
                                            <span className="truncate font-medium" title={name}>{name}</span>
                                            <span className="text-muted-foreground">#{row.id}</span>
                                            {!row.enabled && <span className="text-muted-foreground">({text.disabled})</span>}
                                        </div>
                                    </th>
                                    <td className={`whitespace-nowrap px-1 py-2 sm:px-3 ${full(row) ? 'font-semibold text-destructive' : ''}`}>
                                        {fmt.format(row.active)} / {row.limit ? fmt.format(row.limit) : text.unlimited}
                                    </td>
                                    {'peak' in row && <td className="px-1 py-2 sm:px-3">{fmt.format(row.peak)}</td>}
                                    <td className={`px-2 py-2 sm:px-3 ${alert ? 'font-semibold text-destructive' : 'text-muted-foreground'}`}>
                                        {fmt.format(alert)}
                                    </td>
                                </tr>
                            );
                        })}</tbody>
                    </table>
                )}
            </div>
        </div>
    );
}

export default function ConcurrencyPanel({ hours }: { hours: number }) {
    const lang = resolveLang(useLocale());
    const text = MESSAGES[lang];
    const fmt = useMemo(() => new Intl.NumberFormat(lang), [lang]);
    const { data, isLoading, isError, isStale, refetch, dataUpdatedAt } = useConcurrencyStats(hours);
    const [search, setSearch] = useState('');
    const filter = search.trim().toLowerCase();
    const keys = useMemo(() => [...(data?.keys ?? [])].sort((a, b) =>
        byLoad(a, b) || b.rejected - a.rejected || b.peak - a.peak || byID(a, b)), [data?.keys]);
    const channels = useMemo(() => [...(data?.channels ?? [])].sort((a, b) =>
        b.queued - a.queued || byLoad(a, b) || byID(a, b)), [data?.channels]);
    const summary = [
        [text.active, keys.reduce((n, row) => n + row.active, 0)],
        [text.rejected, keys.reduce((n, row) => n + row.rejected, 0)],
        [text.totalQueued, channels.reduce((n, row) => n + row.queued, 0)],
    ] as const;

    return (
        <section aria-label={text.title} className="min-w-0 shrink-0 rounded-xl border border-border bg-background p-3 sm:p-4">
            <div className="flex flex-wrap items-center justify-between gap-2">
                <div>
                    <h3 className="text-sm font-semibold">{text.title}
                        {dataUpdatedAt > 0 && <span className="ml-2 text-[11px] font-normal tabular-nums text-muted-foreground">
                            {text.updated} {new Date(dataUpdatedAt).toLocaleTimeString(lang)}
                        </span>}
                    </h3>
                    <p className="mt-0.5 text-xs text-muted-foreground">{text.subtitle}</p>
                </div>
                <label className="flex h-8 max-w-full items-center gap-2 rounded-lg border px-2 text-xs focus-within:ring-1 focus-within:ring-ring">
                    <Search className="size-3.5 text-muted-foreground" aria-hidden="true" />
                    <input type="search" aria-label={text.search} placeholder={text.search} value={search}
                        onChange={event => setSearch(event.target.value)} className="min-w-0 bg-transparent outline-none" />
                </label>
            </div>
            {isLoading && <div role="status" className="flex items-center justify-center gap-2 py-6 text-sm">
                <Loader2 className="size-4 animate-spin" aria-hidden="true" />{text.loading}
            </div>}
            {(isError || (data && isStale)) && (
                <div role="alert" className="mt-3 flex items-center gap-2 rounded-lg bg-muted p-2 text-xs">
                    <AlertTriangle className="size-4 shrink-0 text-destructive" aria-hidden="true" />
                    {isError ? data ? text.refreshFailed : text.loadFailed : text.stale}
                    <button className="ml-auto underline" type="button" onClick={() => void refetch()}>{text.retry}</button>
                </div>
            )}
            {data && <>
                <dl className="my-3 grid grid-cols-3 divide-x rounded-lg bg-muted/50 py-2">
                    {summary.map(([label, value], i) => (
                        <div key={label} className="px-2 sm:px-4">
                            <dt className="text-xs text-muted-foreground">{label}</dt>
                            <dd className={`text-lg font-semibold tabular-nums ${i > 0 && value ? 'text-destructive' : ''}`}>{fmt.format(value)}</dd>
                        </div>
                    ))}
                </dl>
                <div className="grid min-w-0 gap-4 lg:grid-cols-2">
                    <LoadTable rows={keys} keys text={text} fmt={fmt} search={filter} />
                    <LoadTable rows={channels} keys={false} text={text} fmt={fmt} search={filter} />
                </div>
                <p className="mt-3 text-xs text-muted-foreground">{text.note}</p>
            </>}
        </section>
    );
}
