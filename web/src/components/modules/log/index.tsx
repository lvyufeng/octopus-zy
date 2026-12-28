import { useState } from 'react';
import { Loader2, Logs } from 'lucide-react';
import { useTranslations } from 'use-intl';
import { useLogs } from '@/api/log';
import { VirtualizedGrid } from '@/components/common/VirtualizedGrid';
import { LogCard } from './Item';
import { LiveMonitor } from './LiveMonitor';

// Log 展示进程内日志概览，并按 RequestID 实时更新卡片。
export function Log() {
    const t = useTranslations('log');
    const [live, setLive] = useState(false);
    const { logs, isLoading, error } = useLogs();

    if (isLoading) {
        return (
            <div className="flex h-full items-center justify-center">
                <Loader2 className="size-6 animate-spin text-muted-foreground" />
            </div>
        );
    }

    return (
        <div className="flex h-full min-h-0 flex-col gap-3">
            <div className="flex shrink-0 items-center gap-3">
                <div className="flex rounded-xl bg-muted p-1 text-sm">
                    {([false, true] as const).map((value) => (
                        <button
                            type="button"
                            key={String(value)}
                            aria-pressed={live === value}
                            className="rounded-lg px-3 py-1.5 text-muted-foreground transition-colors aria-pressed:bg-background aria-pressed:text-foreground aria-pressed:shadow-sm"
                            onClick={() => setLive(value)}
                        >
                            {t(value ? 'live.monitor' : 'live.all')}
                        </button>
                    ))}
                </div>
                {error && <span role="status" className="text-xs text-destructive">{t('list.disconnected')}</span>}
            </div>
            {live ? (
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
