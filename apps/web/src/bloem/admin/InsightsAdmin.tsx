import React, { useState } from 'react';
import { plural, t } from '@lingui/core/macro';
import { useQuery } from '@tanstack/react-query';
import { Link } from '@tanstack/react-router';

import { getFormattingLocale } from '../../i18n/formattingLocale';
import { librariesQueryOptions } from '../../platform/velvet/librarySelection';
import { formatRuntime } from '../movies/formatRuntime';
import {
  insightsQueryOptions,
  INSIGHTS_MAX_DAYS,
  isDateRangeReversed,
  isInsightsRangeTooLong,
  localMidnight,
  type BloemActivityInsights,
  type InsightsFilter,
} from './activityApi';
import { formatWhen, personLabel } from './activityFormat';
import { ColumnChart, InlineBar, RowChart, StackedBar, type ChartColumn } from './insightsCharts';
import PersonPanel from './PersonPanel';
import { openPersonPanel } from './personPanelStore';

type RangePreset = 'last7' | 'last30' | 'last90' | 'custom';

const PRESET_DAYS: Record<Exclude<RangePreset, 'custom'>, number> = {
  last7: 7,
  last30: 30,
  last90: 90,
};

// text-base keeps every field at 16px, so iOS Safari does not zoom in on focus.
const fieldClass =
  'mt-1 min-h-[44px] w-full min-w-0 rounded-md border border-noir-600 bg-noir-850 px-3 text-base text-pearl-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400';
const labelClass = 'min-w-0 text-xs font-medium text-pearl-400';
const panelClass = 'min-w-0 rounded-lg border border-noir-700 bg-noir-900 p-4';
const panelHeadingClass = 'text-sm font-medium text-pearl-200';

/** A local calendar day as YYYY-MM-DD. */
const localDay = (date: Date): string =>
  `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(date.getDate()).padStart(2, '0')}`;

/** The last `days` local days, today included. */
const presetRange = (days: number): Pick<InsightsFilter, 'from' | 'to'> => {
  const now = new Date();
  const first = new Date(now.getFullYear(), now.getMonth(), now.getDate() - (days - 1));
  return { from: localDay(first), to: localDay(now) };
};

/** A YYYY-MM-DD day (as the server bucketed it) read as a local date, for display only. */
const dayDate = (day: string): Date | null => {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day);
  return match ? new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3])) : null;
};

const dayLabel = (day: string): string =>
  dayDate(day)?.toLocaleDateString(getFormattingLocale(), {
    weekday: 'short',
    day: 'numeric',
    month: 'short',
  }) ?? day;

const shortDayLabel = (day: string): string =>
  dayDate(day)?.toLocaleDateString(getFormattingLocale(), { day: 'numeric', month: 'short' }) ??
  day;

const hourLabel = (hour: number): string => `${String(hour).padStart(2, '0')}:00`;
const hourSpanLabel = (hour: number): string =>
  `${hourLabel(hour)}–${String(hour).padStart(2, '0')}:59`;

const count = (value: number): string =>
  Number.isFinite(value) ? value.toLocaleString(getFormattingLocale()) : '0';
const playsText = (plays: number): string => plural(plays, { one: '# play', other: '# plays' });
const runtimeText = (ms: number): string => formatRuntime(ms) || '0m';
const percentText = (fraction: number): string =>
  `${Number.isFinite(fraction) ? Math.round(Math.min(1, Math.max(0, fraction)) * 100) : 0}%`;

/** The index of the largest value; -1 when every value is 0. */
const busiestIndex = (values: readonly number[]): number =>
  values.reduce((best, value, index) => (value > (best < 0 ? 0 : values[best]) ? index : best), -1);

const Kpi: React.FC<{ label: string; children: React.ReactNode }> = ({ label, children }) => (
  <div className="min-w-0 rounded-lg border border-noir-700 bg-noir-900 px-4 py-3">
    <dt className="text-xs font-medium text-pearl-500">{label}</dt>
    <dd className="mt-1 text-2xl font-semibold tabular-nums text-pearl-50">{children}</dd>
  </div>
);

const Panel: React.FC<{
  id: string;
  title: string;
  className?: string;
  children: React.ReactNode;
}> = ({ id, title, className = '', children }) => (
  <section aria-labelledby={id} className={`${panelClass} ${className}`}>
    <h3 id={id} className={panelHeadingClass}>
      {title}
    </h3>
    <div className="mt-3">{children}</div>
  </section>
);

const Empty: React.FC<{ children: React.ReactNode }> = ({ children }) => (
  <p className="text-sm text-pearl-500">{children}</p>
);

const DayCharts: React.FC<{ insights: BloemActivityInsights }> = ({ insights }) => {
  const days = insights.days;
  const dayCount = plural(days.length, { one: '# day', other: '# days' });
  const ticks =
    days.length > 1
      ? [0, Math.floor((days.length - 1) / 2), days.length - 1]
          .filter((index, position, all) => all.indexOf(index) === position)
          .map((index) => ({ index, text: shortDayLabel(days[index].date) }))
      : days.map((day, index) => ({ index, text: shortDayLabel(day.date) }));

  const playColumns: ChartColumn[] = days.map((day) => ({
    key: day.date,
    value: day.plays,
    title: `${dayLabel(day.date)}: ${playsText(day.plays)}`,
  }));
  const busiestPlays = busiestIndex(days.map((day) => day.plays));
  const totalPlays = playsText(insights.plays);
  let playsSummary = t`Plays per day: ${totalPlays} over ${dayCount}`;
  if (busiestPlays >= 0) {
    const busiestDay = dayLabel(days[busiestPlays].date);
    const busiestCount = playsText(days[busiestPlays].plays);
    playsSummary = t`Plays per day: ${totalPlays} over ${dayCount}; busiest ${busiestDay} with ${busiestCount}`;
  }

  const watchColumns: ChartColumn[] = days.map((day) => ({
    key: day.date,
    value: day.watchedMs,
    title: `${dayLabel(day.date)}: ${runtimeText(day.watchedMs)}`,
  }));
  const busiestWatch = busiestIndex(days.map((day) => day.watchedMs));
  const totalWatched = runtimeText(insights.watchedMs);
  let watchSummary = t`Watch time per day: ${totalWatched} over ${dayCount}`;
  if (busiestWatch >= 0) {
    const busiestDay = dayLabel(days[busiestWatch].date);
    const busiestRuntime = runtimeText(days[busiestWatch].watchedMs);
    watchSummary = t`Watch time per day: ${totalWatched} over ${dayCount}; most on ${busiestDay} with ${busiestRuntime}`;
  }

  return (
    <>
      <Panel id="insights-plays-per-day" title={t`Plays per day`}>
        <ColumnChart label={playsSummary} columns={playColumns} ticks={ticks} />
      </Panel>
      <Panel id="insights-watch-per-day" title={t`Watch time per day`}>
        <ColumnChart label={watchSummary} columns={watchColumns} ticks={ticks} />
      </Panel>
    </>
  );
};

const HourChart: React.FC<{ insights: BloemActivityInsights }> = ({ insights }) => {
  const hours = insights.hours;
  const busiest = busiestIndex(hours.map((hour) => hour.plays));
  let summary = t`Plays by hour of day: no plays`;
  if (busiest >= 0) {
    const span = hourSpanLabel(hours[busiest].hour);
    const busiestCount = playsText(hours[busiest].plays);
    summary = t`Plays by hour of day: busiest ${span} with ${busiestCount}`;
  }
  return (
    <Panel id="insights-by-hour" title={t`Plays by hour of day`}>
      <ColumnChart
        label={summary}
        columns={hours.map((hour) => ({
          key: String(hour.hour),
          value: hour.plays,
          title: `${hourSpanLabel(hour.hour)}: ${playsText(hour.plays)}`,
        }))}
        ticks={[0, 6, 12, 18, 23]
          .filter((index) => index < hours.length)
          .map((index) => ({ index, text: hourLabel(hours[index].hour) }))}
      />
    </Panel>
  );
};

const DeliveryChart: React.FC<{ insights: BloemActivityInsights }> = ({ insights }) => {
  const { direct, remux, transcode, transcodeGpu, transcodeSoftware } = insights.delivery;
  // Transcodes with no recorded executor count as neither GPU nor software.
  const transcodeUnknown = Math.max(0, transcode - transcodeGpu - transcodeSoftware);
  const total = direct + remux + transcode;
  const summary =
    total === 0
      ? t`Delivery: no plays`
      : transcodeUnknown > 0
        ? t`Delivery: ${direct} direct, ${remux} remux, ${transcode} transcoded (${transcodeGpu} on the GPU, ${transcodeSoftware} in software, ${transcodeUnknown} unknown)`
        : t`Delivery: ${direct} direct, ${remux} remux, ${transcode} transcoded (${transcodeGpu} on the GPU, ${transcodeSoftware} in software)`;
  const gpuShare = transcode > 0 ? Math.round((transcodeGpu / transcode) * 100) : 0;
  return (
    <Panel id="insights-delivery" title={t`Delivery`}>
      <StackedBar
        label={summary}
        segments={[
          { key: 'direct', label: t`Direct`, value: direct, colorClass: 'bg-crimson-600' },
          { key: 'remux', label: t`Remux`, value: remux, colorClass: 'bg-crimson-400' },
          {
            key: 'gpu',
            label: t`Transcode on the GPU`,
            value: transcodeGpu,
            colorClass: 'bg-crimson-200',
          },
          {
            key: 'software',
            label: t`Transcode in software`,
            value: transcodeSoftware,
            colorClass: 'bg-pearl-500',
          },
          ...(transcodeUnknown > 0
            ? [
                {
                  key: 'unknown',
                  label: t`Transcode, executor unknown`,
                  value: transcodeUnknown,
                  colorClass: 'bg-noir-500',
                },
              ]
            : []),
        ]}
      />
      {transcode > 0 && (
        <p className="mt-3 text-xs text-pearl-500">
          {t`${gpuShare}% of transcodes ran on the GPU.`}
        </p>
      )}
    </Panel>
  );
};

const TopTitles: React.FC<{ insights: BloemActivityInsights }> = ({ insights }) => {
  const titles = insights.topTitles;
  const max = titles.reduce((best, title) => Math.max(best, title.plays), 0);
  return (
    <Panel id="insights-top-titles" title={t`Top titles`}>
      {titles.length === 0 ? (
        <Empty>{t`No titles were played in this range.`}</Empty>
      ) : (
        <ol aria-labelledby="insights-top-titles" className="space-y-3">
          {titles.map((title) => {
            const name = title.sceneTitle || t`Untitled scene`;
            const value = `${playsText(title.plays)} · ${runtimeText(title.watchedMs)}`;
            return (
              <li key={title.sceneId} className="min-w-0 text-sm">
                <div className="flex items-center justify-between gap-3">
                  <Link
                    to="/scene/$id"
                    params={{ id: title.sceneId }}
                    className="inline-flex min-h-[44px] min-w-0 items-center break-words font-medium text-pearl-100 hover:text-crimson-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 sm:min-h-0"
                  >
                    {name}
                  </Link>
                  <span className="shrink-0 tabular-nums text-pearl-400">{value}</span>
                </div>
                {title.libraryName && <p className="text-xs text-pearl-500">{title.libraryName}</p>}
                <InlineBar value={title.plays} max={max} title={`${name}: ${value}`} />
              </li>
            );
          })}
        </ol>
      )}
    </Panel>
  );
};

const TopPeople: React.FC<{ insights: BloemActivityInsights }> = ({ insights }) => {
  const people = insights.topPeople;
  const max = people.reduce((best, person) => Math.max(best, person.watchedMs), 0);
  return (
    <Panel id="insights-top-people" title={t`Top people`}>
      {people.length === 0 ? (
        <Empty>{t`Nobody watched anything in this range.`}</Empty>
      ) : (
        <ol aria-labelledby="insights-top-people" className="space-y-3">
          {people.map((person) => {
            const name = personLabel(person);
            const value = `${runtimeText(person.watchedMs)} · ${playsText(person.plays)}`;
            return (
              <li key={person.accountDigest} className="min-w-0 text-sm">
                <div className="flex items-center justify-between gap-3">
                  <button
                    type="button"
                    onClick={() => openPersonPanel(person.accountDigest)}
                    className="min-h-[44px] min-w-0 break-words text-start font-medium text-pearl-100 underline-offset-2 hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400 sm:min-h-0"
                  >
                    {name}
                  </button>
                  <span className="shrink-0 tabular-nums text-pearl-400">{value}</span>
                </div>
                <InlineBar value={person.watchedMs} max={max} title={`${name}: ${value}`} />
              </li>
            );
          })}
        </ol>
      )}
    </Panel>
  );
};

const LibraryChart: React.FC<{ insights: BloemActivityInsights }> = ({ insights }) => {
  const rows = insights.libraries.map((library) => {
    const name = library.libraryName || t`Removed library`;
    return {
      key: library.libraryId,
      label: name,
      value: library.plays,
      valueText: playsText(library.plays),
      title: `${name}: ${playsText(library.plays)} · ${runtimeText(library.watchedMs)}`,
    };
  });
  const list = rows.map((row) => `${row.label} ${row.valueText}`).join(', ');
  return (
    <Panel id="insights-by-library" title={t`Plays by library`}>
      {rows.length === 0 ? (
        <Empty>{t`No library had a play in this range.`}</Empty>
      ) : (
        <RowChart label={t`Plays by library: ${list}`} rows={rows} />
      )}
    </Panel>
  );
};

const InsightsBody: React.FC<{ insights: BloemActivityInsights }> = ({ insights }) => {
  const peakAt = insights.peakAt ? formatWhen(insights.peakAt) : '';
  return (
    <>
      <dl className="grid grid-cols-2 gap-3 sm:grid-cols-3 xl:grid-cols-5">
        <Kpi label={t`Plays`}>{count(insights.plays)}</Kpi>
        <Kpi label={t`Watch time`}>{runtimeText(insights.watchedMs)}</Kpi>
        <Kpi label={t`Completed`}>{percentText(insights.completionRate)}</Kpi>
        <Kpi label={t`Peak streams`}>
          {count(insights.peakConcurrent)}
          {insights.peakConcurrent > 0 && peakAt && (
            <span className="mt-0.5 block text-xs font-normal text-pearl-400">{t`at ${peakAt}`}</span>
          )}
        </Kpi>
        <Kpi label={t`Viewers`}>{count(insights.viewers)}</Kpi>
      </dl>

      <div className="mt-4 grid grid-cols-1 gap-4 lg:grid-cols-2">
        <DayCharts insights={insights} />
        <HourChart insights={insights} />
        <DeliveryChart insights={insights} />
        <TopTitles insights={insights} />
        <TopPeople insights={insights} />
        <LibraryChart insights={insights} />
      </div>
    </>
  );
};

/**
 * Viewing statistics over a range of local days (Bloem): totals, per-day and per-hour charts,
 * top titles and people, delivery and libraries. Days and hours are the browser's time zone.
 */
const InsightsAdmin: React.FC = () => {
  const [preset, setPreset] = useState<RangePreset>('last30');
  const [custom, setCustom] = useState(() => presetRange(PRESET_DAYS.last30));
  const [libraryId, setLibraryId] = useState('');
  const libraries = useQuery(librariesQueryOptions());

  const range = preset === 'custom' ? custom : presetRange(PRESET_DAYS[preset]);
  const filter: InsightsFilter = { ...range, libraryId };
  const reversed = isDateRangeReversed(filter);
  const tooLong = !reversed && isInsightsRangeTooLong(filter);
  const incomplete = localMidnight(filter.from) === null || localMidnight(filter.to) === null;
  const query = useQuery(insightsQueryOptions(filter));

  const choosePreset = (next: RangePreset) => {
    // Custom starts from the range on screen, so the dates are a small edit away.
    if (next === 'custom' && preset !== 'custom') setCustom(range);
    setPreset(next);
  };

  return (
    <section id="insights" aria-labelledby="insights-heading" className="admin-section-anchor">
      <h2 id="insights-heading" className="text-lg font-semibold text-pearl-50">
        {t`Insights`}
      </h2>
      <p className="mt-1 max-w-2xl text-sm text-pearl-500">
        {t`Viewing totals and trends over a range of days. Days and hours are in your time zone; each viewing counts once, at the hour it started.`}
      </p>

      <div className="mt-5 grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4">
        <label className={labelClass}>
          {t`Range`}
          <select
            value={preset}
            onChange={(event) => choosePreset(event.target.value as RangePreset)}
            className={fieldClass}
          >
            <option value="last7">{t`Last 7 days`}</option>
            <option value="last30">{t`Last 30 days`}</option>
            <option value="last90">{t`Last 90 days`}</option>
            <option value="custom">{t`Custom`}</option>
          </select>
        </label>
        {preset === 'custom' && (
          <>
            <label className={labelClass}>
              {t`From`}
              <input
                type="date"
                value={custom.from}
                max={custom.to || undefined}
                onChange={(event) =>
                  setCustom((current) => ({ ...current, from: event.target.value }))
                }
                className={fieldClass}
              />
            </label>
            <label className={labelClass}>
              {t`To`}
              <input
                type="date"
                value={custom.to}
                min={custom.from || undefined}
                onChange={(event) =>
                  setCustom((current) => ({ ...current, to: event.target.value }))
                }
                className={fieldClass}
              />
            </label>
          </>
        )}
        <label className={labelClass}>
          {t`Library`}
          <select
            value={libraryId}
            onChange={(event) => setLibraryId(event.target.value)}
            className={fieldClass}
          >
            <option value="">{t`All libraries`}</option>
            {(libraries.data ?? []).map((library) => (
              <option key={library.id} value={library.id}>
                {library.name}
              </option>
            ))}
          </select>
        </label>
      </div>

      {reversed && (
        <p role="alert" className="mt-4 text-sm text-crimson-300">
          {t`The end date is before the start date.`}
        </p>
      )}
      {tooLong && (
        <p role="alert" className="mt-4 text-sm text-crimson-300">
          {t`Choose at most ${INSIGHTS_MAX_DAYS} days: the play log keeps only the last year.`}
        </p>
      )}
      {incomplete && !reversed && (
        <p className="mt-4 text-sm text-pearl-500">{t`Choose a start and an end date.`}</p>
      )}
      {query.isError && (
        <p role="alert" className="mt-4 text-sm text-crimson-300">
          {t`Couldn’t load insights — try refreshing`}
        </p>
      )}

      <div className="mt-6" aria-busy={query.isFetching}>
        {query.data ? (
          <div className={query.isPlaceholderData ? 'opacity-60 transition-opacity' : undefined}>
            <InsightsBody insights={query.data} />
          </div>
        ) : query.isPending && !reversed && !incomplete && !tooLong ? (
          <p role="status" className="text-sm text-pearl-500">
            {t`Loading insights…`}
          </p>
        ) : null}
      </div>
      <PersonPanel />
    </section>
  );
};

export default InsightsAdmin;
