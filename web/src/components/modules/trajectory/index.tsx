import { useMemo, useState } from 'react';
import { useTranslations } from 'use-intl';
import { Loader2, Package, Route } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { toast } from '@/components/common/Toast';
import {
    useTrajectoryDays,
    useArchiveTrajectory,
    useDownloadTrajectoryDay,
} from '@/api/endpoints/trajectory';
import { useSettingList, SettingKey } from '@/api/endpoints/setting';
import { TrajectoryDayItem } from './Item';

/**
 * 轨迹页面
 * - 按天列出已采集的 Claude Code 轨迹，最新在前
 * - 每天都可以单独下载（已归档的直接给归档包，当天的现场打包）
 * - 保留天数由设置页的「归档保留天数」控制，过期的天会自动消失
 */
export function Trajectory() {
    const t = useTranslations('trajectory');
    const { data: settings } = useSettingList();
    const { data: days, isLoading } = useTrajectoryDays();
    const archiveNow = useArchiveTrajectory();
    const download = useDownloadTrajectoryDay();

    // 同时点多个下载时要各自转圈，所以按日期记录进行中的项。
    const [downloading, setDownloading] = useState<string | null>(null);

    const enabled = useMemo(() => {
        return settings?.find((s) => s.key === SettingKey.TrajectoryDumpEnabled)?.value === 'true';
    }, [settings]);

    const today = useMemo(() => {
        const now = new Date();
        const month = `${now.getMonth() + 1}`.padStart(2, '0');
        const date = `${now.getDate()}`.padStart(2, '0');
        return `${now.getFullYear()}-${month}-${date}`;
    }, []);

    const handleDownload = (date: string) => {
        setDownloading(date);
        download.mutate(date, {
            onError: () => toast.error(t('download.failed')),
            onSettled: () => setDownloading(null),
        });
    };

    const handleArchiveNow = () => {
        archiveNow.mutate(undefined, {
            onSuccess: (result) => {
                toast.success(t('archive.success', { count: result?.sessions ?? 0 }));
            },
            onError: () => toast.error(t('archive.failed')),
        });
    };

    if (isLoading) {
        return (
            <div className="flex items-center justify-center py-16">
                <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
            </div>
        );
    }

    return (
        <div className="space-y-4">
            <div className="flex items-center justify-between gap-4">
                <div className="flex items-center gap-2">
                    <Route className="h-5 w-5 text-muted-foreground" />
                    <span className="text-sm text-muted-foreground">
                        {enabled ? t('status.on') : t('status.off')}
                    </span>
                </div>
                <Button
                    variant="outline"
                    size="sm"
                    className="rounded-xl"
                    onClick={handleArchiveNow}
                    disabled={archiveNow.isPending}
                >
                    <Package className="mr-1 h-4 w-4" />
                    {archiveNow.isPending ? t('archive.running') : t('archive.button')}
                </Button>
            </div>

            {!days || days.length === 0 ? (
                <div className="flex flex-col items-center gap-2 rounded-3xl border border-border bg-card py-16">
                    <Route className="h-8 w-8 text-muted-foreground" />
                    <span className="text-sm text-muted-foreground">
                        {enabled ? t('empty.enabled') : t('empty.disabled')}
                    </span>
                </div>
            ) : (
                <div className="space-y-2">
                    {days.map((day) => (
                        <TrajectoryDayItem
                            key={day.date}
                            day={day}
                            isToday={day.date === today}
                            downloading={downloading === day.date}
                            onDownload={handleDownload}
                        />
                    ))}
                </div>
            )}
        </div>
    );
}
