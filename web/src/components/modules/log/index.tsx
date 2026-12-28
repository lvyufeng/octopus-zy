import { useState } from 'react';
import { Loader2, Logs } from 'lucide-react';
import { useLocale, useTranslations } from 'use-intl';
import { useLogs } from '@/api/log';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';
import { LogCard } from './Item';
import { LiveMonitor } from './LiveMonitor';
import { RoutingStats } from './RoutingStats';

type LogView = 'all' | 'live' | 'stats';

// 统计页签的本地标签，与统计面板一样独立于全局词典。
function routingStatsTabLabel(locale: string | undefined): string {
    const value = (locale ?? '').toLowerCase();
    if (value.startsWith('zh')) {
        return /(hant|tw|hk|mo)/.test(value) ? '路由統計' : '路由统计';
    }
    return 'Routing stats';
}

// Log 展示进程内日志概览，并按 RequestID 实时更新卡片；可切换到路由统计面板。
export function Log() {
    const t = useTranslations('log');
    const locale = useLocale();
    const [view, setView] = useState<LogView>('all');
    const { logs, isLoading, error } = useLogs();

    if (isLoading && view !== 'stats') {
        return (
            <div className="flex h-full items-center justify-center">
                <Loader2 className="size-6 animate-spin text-muted-foreground" />
            </div>
        );
    }

    const views: { value: LogView; label: string }[] = [
        { value: 'all', label: t('live.all') },
        { value: 'live', label: t('live.monitor') },
        { value: 'stats', label: routingStatsTabLabel(locale) },
    ];

    return (
        <div className="flex h-full min-h-0 flex-col gap-3">
            <div className="flex shrink-0 flex-wrap items-center gap-3">
                <div className="flex rounded-xl bg-muted p-1 text-sm">
                    {views.map(({ value, label }) => (
                        <button
                            type="button"
                            key={value}
                            aria-pressed={view === value}
                            className="rounded-lg px-3 py-1.5 text-muted-foreground transition-colors aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-sm"
                            onClick={() => setView(value)}
                        >
                            {label}
                        </button>
                    ))}
                </div>
                {error && view !== 'stats' && <span role="status" className="text-xs text-destructive">{t('list.disconnected')}</span>}
            </div>
            {view === 'stats' ? (
                <RoutingStats />
            ) : view === 'live' ? (
                <LiveMonitor logs={logs} disconnected={!!error} />
            ) : !logs.length ? (
                <div className="flex flex-1 flex-col items-center justify-center gap-3 text-sm text-muted-foreground">
                    <Logs className="size-8" />
                    {t('list.empty')}
                </div>
            ) : (
                <div className="min-h-0 flex-1">
                    <VirtualizedGrid
                        items={logs}
                        layout="list"
                        columns={{ default: 1 }}
                        estimateItemHeight={104}
                        overscan={8}
                        getItemKey={(log) => `log-${log.id}`}
                        renderItem={(log) => <LogCard log={log} />}
                    />
                </div>
            )}
        </div>
    );
}
