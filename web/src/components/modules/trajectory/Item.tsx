import { useTranslations } from 'use-intl';
import { Download, Loader2, Package, PencilLine } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import type { TrajectoryDay } from '@/api/endpoints/trajectory';

function formatSize(bytes: number) {
    if (bytes < 1024) return `${bytes} B`;
    if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
    if (bytes < 1024 * 1024 * 1024) return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
    return `${(bytes / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

interface Props {
    day: TrajectoryDay;
    isToday: boolean;
    downloading: boolean;
    onDownload: (date: string) => void;
}

export function TrajectoryDayItem({ day, isToday, downloading, onDownload }: Props) {
    const t = useTranslations('trajectory');

    return (
        <div className="flex items-center justify-between gap-4 rounded-3xl border border-border bg-card p-4">
            <div className="flex min-w-0 items-center gap-3">
                {day.archived ? (
                    <Package className="h-5 w-5 shrink-0 text-muted-foreground" />
                ) : (
                    <PencilLine className="h-5 w-5 shrink-0 text-muted-foreground" />
                )}
                <div className="flex min-w-0 flex-col">
                    <div className="flex items-center gap-2">
                        <span className="truncate text-sm font-medium">{day.date}</span>
                        {isToday && (
                            <Badge variant="secondary" className="rounded-lg">
                                {t('badge.today')}
                            </Badge>
                        )}
                        <Badge variant="outline" className="rounded-lg">
                            {day.archived ? t('badge.archived') : t('badge.collecting')}
                        </Badge>
                    </div>
                    <span className="truncate text-xs text-muted-foreground">
                        {day.archived && day.sessions === 0
                            ? formatSize(day.size)
                            : t('item.stats', {
                                sessions: day.sessions,
                                size: formatSize(day.size),
                            })}
                    </span>
                </div>
            </div>

            <Button
                variant="outline"
                size="sm"
                className="shrink-0 rounded-xl"
                onClick={() => onDownload(day.date)}
                disabled={downloading}
                aria-label={t('download.label', { date: day.date })}
            >
                {downloading ? (
                    <Loader2 className="h-4 w-4 animate-spin" />
                ) : (
                    <Download className="h-4 w-4" />
                )}
                <span className="ml-1">{t('download.button')}</span>
            </Button>
        </div>
    );
}
