import { useEffect, useState } from 'react';
import { Activity, Clock3, Database, Radio, Square } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { toast } from 'sonner';
import { useStopRequest, type RelayLogOverview } from '@/api/log';
import { Button } from '@/components/ui/button';
import { cn } from '@/lib/utils';

type ChannelLoad = { name: string; limit: number; active: number; queued: number };

function summarize(logs: RelayLogOverview[]) {
    const active: RelayLogOverview[] = [];
    const channels = new Map<number, ChannelLoad>();
    let inFlight = 0, streaming = 0, queued = 0;
    let cached = 0, input = 0, samples = 0;

    for (const log of logs) {
        if (log.status !== 'running' && log.status !== 'committed') {
            // 亲和只说明选中了同一成员。缓存读取率仅使用上游实际报告的用量。
            const read = log.usage?.prompt_tokens_details?.cached_tokens;
            if (samples < 50 && log.status === 'success' && read != null && log.usage.prompt_tokens > 0) {
                input += log.usage.prompt_tokens;
                cached += read;
                samples++;
            }
            continue;
        }
        active.push(log);
        const sending = !log.waiting_capacity && (log.sending || log.status === 'committed');
        if (sending) inFlight++;
        if (log.status === 'committed' && log.first_token_duration > 0) streaming++;
        if (log.waiting_capacity) queued++;
        if (!log.channel_id || (!sending && !log.waiting_capacity)) continue;
        const channel = channels.get(log.channel_id) ?? {
            name: log.channel_name || log.target_channel_key,
            limit: log.channel_limit ?? 0,
            active: 0,
            queued: 0,
        };
        if (sending) channel.active++;
        if (log.waiting_capacity) channel.queued++;
        channels.set(log.channel_id, channel);
    }
    return { active, channels, inFlight, streaming, queued, input, cached, samples };
}

export function LiveMonitor({ logs, disconnected }: { logs: RelayLogOverview[]; disconnected: boolean }) {
    const t = useTranslations('log.live');
    const stop = useStopRequest();
    const [now, setNow] = useState(() => Date.now());
    const { active, channels, inFlight, streaming, queued, input, cached, samples } = summarize(logs);
    const running = active.length > 0;
    useEffect(() => {
        if (!running) return;
        const timer = window.setInterval(() => setNow(Date.now()), 1000);
        return () => window.clearInterval(timer);
    }, [running]);

    const stats = [
        { title: t('inFlight'), value: inFlight, icon: Activity, color: 'text-blue-500' },
        { title: t('streaming'), value: streaming, icon: Radio, color: 'text-emerald-500' },
        { title: t('queued'), value: queued, icon: Clock3, color: 'text-amber-500' },
        { title: t('cacheRead'), value: input ? `${(100 * cached / input).toFixed(1)}%` : '—', icon: Database, color: 'text-violet-500' },
    ];
    return (
        <div className="min-h-0 flex-1 space-y-5 overflow-y-auto pb-4">
            <section>
                <div className="grid grid-cols-2 gap-2 sm:grid-cols-4">
                    {stats.map(({ title, value, icon: Icon, color }) => (
                        <div key={title} className="rounded-2xl border bg-card p-3">
                            <div className="flex items-center gap-2 text-xs text-muted-foreground">
                                <Icon className={cn('size-4 shrink-0', color)} />
                                {title}
                            </div>
                            <div className="mt-1 text-xl font-semibold tabular-nums">{value}</div>
                        </div>
                    ))}
                </div>
                <p className="mt-2 text-xs text-muted-foreground">{t('cacheHint', { count: samples })}</p>
            </section>

            {channels.size > 0 && (
                <section>
                    <h3 className="mb-2 text-sm font-medium">{t('channels')}</h3>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-2 xl:grid-cols-3">
                        {Array.from(channels, ([id, ch]) => (
                            <div key={id} className="min-w-0 rounded-xl border p-3">
                                <div className="flex items-center gap-2 text-sm">
                                    <span className="flex-1 truncate" title={ch.name}>{ch.name}</span>
                                    {ch.queued > 0 && <span className="text-xs text-amber-600 dark:text-amber-400">{t('queued')} {ch.queued}</span>}
                                    <span className="tabular-nums">{ch.active} / {ch.limit || t('unlimited')}</span>
                                </div>
                                {ch.limit > 0 && (
                                    <div className="mt-2 h-1.5 overflow-hidden rounded-full bg-muted">
                                        <div className={cn('h-full rounded-full transition-all', ch.active >= ch.limit ? 'bg-amber-500' : 'bg-emerald-500')}
                                            style={{ width: Math.min(100, ch.active / ch.limit * 100) + '%' }} />
                                    </div>
                                )}
                            </div>
                        ))}
                    </div>
                </section>
            )}

            <section>
                <h3 className="mb-2 text-sm font-medium">{t('requests')} · {active.length}</h3>
                <div className="divide-y rounded-2xl border bg-card">
                    {!running && <p className="p-8 text-center text-sm text-muted-foreground">{t('empty')}</p>}
                    {active.map((log) => {
                        const elapsed = Math.max(0, now - Date.parse(log.started_at));
                        const status = log.waiting_capacity ? 'queued' : log.status === 'committed' ? 'streaming'
                            : log.sending ? 'waiting' : 'retrying';
                        return (
                            <article key={log.id} className="min-w-0 space-y-2 p-3 text-sm">
                                <div className="flex items-center gap-2">
                                    <div className="min-w-0 flex-1">
                                        <div className="truncate font-medium">{log.model} · {log.api_key_name || '—'}</div>
                                        <div className="truncate text-xs text-muted-foreground">
                                            #{log.id} · {log.channel_name || '—'} {log.target_model && !log.waiting_capacity && `/ ${log.target_model}`}
                                        </div>
                                    </div>
                                    <span className={cn('shrink-0 text-xs font-medium', log.waiting_capacity ? 'text-amber-600 dark:text-amber-400' : 'text-emerald-600 dark:text-emerald-400')}>
                                        {t(status)}
                                    </span>
                                    <Button variant="outline" size="sm" disabled={disconnected || stop.isPending}
                                        onClick={() => {
                                            if (window.confirm(t('confirmStop') + ' #' + log.id)) {
                                                stop.mutate({ requestId: log.id }, { onError: () => toast.error(t('stopFailed')) });
                                            }
                                        }}>
                                        <Square className="size-3" />{t('stop')}
                                    </Button>
                                </div>
                                <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs tabular-nums text-muted-foreground">
                                    {log.route_reason && <span className="rounded-md bg-muted px-2 py-1 text-foreground">{t(log.route_reason)}</span>}
                                    <span>{t('elapsed')} {(elapsed / 1000).toFixed(1)} s</span>
                                    <span>{t('round')} {log.round}</span>
                                    {log.first_token_duration > 0 && <span>{t('firstToken')} {Math.round(log.first_token_duration / 1e6)} ms</span>}
                                    {log.stream_duration > 0 && <span>{(log.output_chars * 1e9 / log.stream_duration).toFixed(1)} {t('eventsPerSec')}</span>}
                                </div>
                                {!!log.route_history?.length && (
                                    <p className="text-xs break-words text-muted-foreground">
                                        {log.route_history.map((r) => `#${r.round} ${r.channel} (${t(r.reason)})`).join(' → ')}
                                    </p>
                                )}
                            </article>
                        );
                    })}
                </div>
            </section>
        </div>
    );
}
