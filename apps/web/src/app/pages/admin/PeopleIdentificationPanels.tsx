import React, { useState } from 'react';
import { t } from '@lingui/core/macro';

import {
  cancelPeopleOperationalJob,
  listPeopleClusterMembers,
  mutatePeopleClusters,
  protectedPeopleExportURL,
  restoreProtectedPeopleExport,
  retryPeopleOperationalJob,
  uninstallPeopleIdentification,
  type PeopleCluster,
  type PeopleClusterMember,
  type PeopleModelIdentity,
  type PeopleModelStatus,
  type PeopleOperationalJob,
  type PeoplePolicy,
} from '../../../platform/admin/peopleIdentificationApi';

export const actionClass =
  'min-h-[44px] rounded-md bg-crimson-700 px-4 py-2 text-sm font-medium text-white transition hover:bg-crimson-600 disabled:cursor-not-allowed disabled:opacity-50';
export const quietActionClass =
  'min-h-[44px] rounded-md border border-noir-600 bg-noir-800 px-4 py-2 text-sm text-pearl-200 transition hover:border-noir-500 hover:bg-noir-700 disabled:cursor-not-allowed disabled:opacity-50';

const jobProgressUnitLabel = (unit: string): string => {
  switch (unit) {
    case 'image':
    case 'images':
      return t`images`;
    case 'reference':
    case 'references':
      return t`references`;
    case 'task':
    case 'tasks':
      return t`tasks`;
    default:
      return t`items`;
  }
};

const jobFailureLabel = (): string =>
  t`The task did not complete. Retry it, or check the server logs if it fails again.`;

export const Section: React.FC<{
  title: string;
  description?: string;
  children: React.ReactNode;
}> = ({ title, description, children }) => (
  <section className="space-y-2">
    <div className="px-1">
      <h2 className="text-sm font-medium text-pearl-200">{title}</h2>
      {description ? <p className="mt-1 text-xs leading-5 text-pearl-500">{description}</p> : null}
    </div>
    <div className="space-y-4 rounded-lg border border-noir-700 bg-noir-850 p-4">{children}</div>
  </section>
);

export const Field: React.FC<{
  label: string;
  value: string | number;
  onChange: (value: string) => void;
  type?: 'text' | 'number';
  min?: number;
  max?: number;
  step?: number;
  readOnly?: boolean;
}> = ({ label, value, onChange, type = 'text', min, max, step, readOnly }) => (
  <label className="block space-y-1 text-sm text-pearl-300">
    <span>{label}</span>
    <input
      type={type}
      value={value}
      min={min}
      max={max}
      step={step}
      readOnly={readOnly}
      onChange={(event) => onChange(event.target.value)}
      className="min-h-[44px] w-full rounded-md border border-noir-600 bg-noir-900 px-3 text-pearl-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-crimson-400"
    />
  </label>
);

const emptyModel: PeopleModelIdentity = {
  name: 'sface',
  version: '',
  dimension: 128,
  recipe: 'yunet-sface-v1',
};

interface ModelLifecyclePanelProps {
  libraryId: string;
  models: PeopleModelStatus[];
  pending: boolean;
  calibration: Pick<
    PeoplePolicy,
    'matchThreshold' | 'separationThreshold' | 'expansionThreshold' | 'unknownClusterThreshold'
  >;
  runTask: (task: string, payload: unknown) => void;
  statusLabel: (status: string) => string;
}

export const ModelLifecyclePanel: React.FC<ModelLifecyclePanelProps> = ({
  libraryId,
  models,
  pending,
  calibration,
  runTask,
  statusLabel,
}) => {
  const [model, setModel] = useState<PeopleModelIdentity>(emptyModel);
  const [buildId, setBuildId] = useState('');
  const [expectedReferences, setExpectedReferences] = useState(1);
  const [reference, setReference] = useState({ performerId: '', imageId: '' });
  const unavailable = pending || !buildId || !model.version;

  return (
    <Section
      title={t`Model lifecycle`}
      description={t`New model versions build into an isolated index. Activation requires the declared reference count; rollback keeps the previous model available.`}
    >
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label={t`Build ID`} value={buildId} onChange={setBuildId} />
        <Field
          label={t`Model name`}
          value={model.name}
          onChange={(value) => setModel((item) => ({ ...item, name: value }))}
        />
        <Field
          label={t`Model version`}
          value={model.version}
          onChange={(value) => setModel((item) => ({ ...item, version: value }))}
        />
        <Field
          label={t`Recipe`}
          value={model.recipe}
          onChange={(value) => setModel((item) => ({ ...item, recipe: value }))}
        />
        <Field
          label={t`Vector dimension`}
          type="number"
          min={1}
          max={1024}
          value={model.dimension}
          onChange={(value) => setModel((item) => ({ ...item, dimension: Number(value) }))}
        />
        <Field
          label={t`Expected references`}
          type="number"
          min={1}
          max={300000}
          value={expectedReferences}
          onChange={(value) => setExpectedReferences(Number(value))}
        />
      </div>
      <div className="flex flex-wrap gap-2">
        <button
          className={quietActionClass}
          disabled={unavailable}
          onClick={() =>
            runTask('rebuild-model', {
              operation: 'begin',
              buildId,
              model,
              expectedReferences,
              calibration,
            })
          }
        >{t`Begin isolated build`}</button>
        <button
          className={actionClass}
          disabled={unavailable}
          onClick={() => runTask('rebuild-model', { operation: 'activate', buildId, model })}
        >{t`Activate completed build`}</button>
        <button
          className={quietActionClass}
          disabled={unavailable}
          onClick={() => runTask('rebuild-model', { operation: 'rollback', buildId, model })}
        >{t`Roll back model`}</button>
      </div>
      <div className="grid gap-3 border-t border-noir-700 pt-4 sm:grid-cols-2">
        <Field
          label={t`Reference performer ID`}
          value={reference.performerId}
          onChange={(value) => setReference((item) => ({ ...item, performerId: value }))}
        />
        <Field
          label={t`Reference image ID`}
          value={reference.imageId}
          onChange={(value) => setReference((item) => ({ ...item, imageId: value }))}
        />
      </div>
      <button
        className={quietActionClass}
        disabled={unavailable || !libraryId || !reference.performerId || !reference.imageId}
        onClick={() =>
          runTask('rebuild-model', {
            operation: 'stage-reference',
            buildId,
            model,
            libraryId,
            performerId: reference.performerId,
            imageId: reference.imageId,
          })
        }
      >
        {t`Stage verified reference`}
      </button>
      {models.map((item) => (
        <p
          key={`${item.identity.name}:${item.identity.version}`}
          className="text-xs text-pearl-500"
        >
          {item.identity.name} {item.identity.version} · {statusLabel(item.status)} ·{' '}
          {item.stagedReferenceCount}/{item.expectedReferenceCount}
        </p>
      ))}
    </Section>
  );
};

interface BackgroundWorkPanelProps {
  jobs: PeopleOperationalJob[];
  pending: boolean;
  numberFormat: Intl.NumberFormat;
  statusLabel: (status: string) => string;
  operate: (operation: () => Promise<unknown>) => void;
}

export const BackgroundWorkPanel: React.FC<BackgroundWorkPanelProps> = ({
  jobs,
  pending,
  numberFormat,
  statusLabel,
  operate,
}) => (
  <Section
    title={t`Background work`}
    description={t`Long-running analysis and model tasks are durable. Failed tasks retry automatically up to the displayed attempt limit; use the relevant action above to run a terminal task again.`}
  >
    {jobs.length === 0 ? (
      <p className="text-sm text-pearl-500">{t`No recent plugin jobs.`}</p>
    ) : (
      <ul className="divide-y divide-noir-700">
        {jobs.map((job) => {
          const active = ['queued', 'running', 'cancelling'].includes(job.status);
          return (
            <li
              key={job.id}
              className="flex flex-col gap-2 py-3 sm:flex-row sm:items-center sm:justify-between"
            >
              <div className="text-sm">
                <p className="text-pearl-200">
                  {statusLabel(job.status)} ·{' '}
                  {t`attempt ${numberFormat.format(job.attempt)} of ${numberFormat.format(job.maxAttempts)}`}
                </p>
                <p className="mt-1 text-xs text-pearl-500">
                  {job.progress.total > 0
                    ? t`${numberFormat.format(job.progress.current)} of ${numberFormat.format(job.progress.total)} ${jobProgressUnitLabel(job.progress.unit)}`
                    : job.errorMessage
                      ? jobFailureLabel()
                      : t`Waiting for progress`}
                </p>
              </div>
              {active && job.status !== 'cancelling' ? (
                <button
                  className={quietActionClass}
                  disabled={pending}
                  onClick={() => operate(() => cancelPeopleOperationalJob(job))}
                >{t`Cancel task`}</button>
              ) : ['failed', 'cancelled'].includes(job.status) ? (
                <button
                  className={quietActionClass}
                  disabled={pending}
                  onClick={() => operate(() => retryPeopleOperationalJob(job))}
                >{t`Retry task`}</button>
              ) : null}
            </li>
          );
        })}
      </ul>
    )}
  </Section>
);

interface ClusterReviewPanelProps {
  clusters: PeopleCluster[];
  libraryId: string;
  pending: boolean;
  numberFormat: Intl.NumberFormat;
  statusLabel: (status: string) => string;
  runTask: (task: string, payload: unknown) => void;
  operate: (operation: () => Promise<unknown>) => void;
  onNotice: (message: string) => void;
}

export const ClusterReviewPanel: React.FC<ClusterReviewPanelProps> = ({
  clusters,
  libraryId,
  pending,
  numberFormat,
  statusLabel,
  runTask,
  operate,
  onNotice,
}) => {
  const [selected, setSelected] = useState<string[]>([]);
  const [names, setNames] = useState<Record<string, string>>({});
  const [performers, setPerformers] = useState<Record<string, string>>({});
  const [splitGroups, setSplitGroups] = useState<Record<string, 'a' | 'b'>>({});
  const [loadedMembers, setLoadedMembers] = useState<
    Record<string, { items: PeopleClusterMember[]; nextCursor: string }>
  >({});
  const selectedRecords = clusters.filter((cluster) => selected.includes(cluster.id));
  const toggle = (id: string) =>
    setSelected((current) =>
      current.includes(id) ? current.filter((candidate) => candidate !== id) : [...current, id]
    );
  const split = (cluster: PeopleCluster) => {
    const members = loadedMembers[cluster.id]?.items ?? cluster.members;
    const groups: [PeopleClusterMember[], PeopleClusterMember[]] = [[], []];
    for (const member of members) {
      const target = splitGroups[`${cluster.id}:${member.imageId}:${member.detectionId}`];
      if (target === 'a') groups[0].push(member);
      if (target === 'b') groups[1].push(member);
    }
    if (
      groups[0].length === 0 ||
      groups[1].length === 0 ||
      groups[0].length + groups[1].length !== cluster.memberCount
    )
      return;
    operate(() =>
      mutatePeopleClusters({
        operation: 'split',
        clusterId: cluster.id,
        groups: groups.map((group) =>
          group.map(({ imageId, detectionId }) => ({ imageId, detectionId }))
        ),
      })
    );
  };

  return (
    <Section
      title={t`Unknown clusters`}
      description={t`Name, merge, keep apart, or split unrecognized face groups. These decisions are durable and actor-audited.`}
    >
      {clusters.length === 0 ? (
        <p className="text-sm text-pearl-500">{t`No unknown clusters.`}</p>
      ) : null}
      {clusters.map((cluster) => (
        <div
          key={cluster.id}
          className="space-y-3 border-b border-noir-700 pb-4 last:border-0 last:pb-0"
        >
          <div className="flex items-start gap-3">
            <input
              type="checkbox"
              checked={selected.includes(cluster.id)}
              onChange={() => toggle(cluster.id)}
              aria-label={t`Select cluster ${cluster.id}`}
              className="mt-1"
            />
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm text-pearl-200">{cluster.name || cluster.id}</p>
              <p className="text-xs text-pearl-500">{t`${numberFormat.format(cluster.memberCount)} faces · ${statusLabel(cluster.status)}`}</p>
            </div>
          </div>
          <div className="flex flex-col gap-2 sm:flex-row">
            <input
              value={names[cluster.id] ?? cluster.name}
              onChange={(event) =>
                setNames((current) => ({ ...current, [cluster.id]: event.target.value }))
              }
              aria-label={t`Cluster name`}
              className="min-h-[44px] flex-1 rounded-md border border-noir-600 bg-noir-900 px-3 text-sm"
            />
            <button
              className={quietActionClass}
              disabled={pending || !(names[cluster.id] ?? cluster.name).trim()}
              onClick={() =>
                operate(() =>
                  mutatePeopleClusters({
                    operation: 'name',
                    clusterId: cluster.id,
                    name: (names[cluster.id] ?? cluster.name).trim(),
                  })
                )
              }
            >{t`Save name`}</button>
          </div>
          <div className="flex flex-col gap-2 sm:flex-row">
            <input
              value={performers[cluster.id] ?? cluster.performerId ?? ''}
              onChange={(event) =>
                setPerformers((current) => ({ ...current, [cluster.id]: event.target.value }))
              }
              aria-label={t`Performer ID for cluster`}
              placeholder={t`Performer ID`}
              className="min-h-[44px] flex-1 rounded-md border border-noir-600 bg-noir-900 px-3 text-sm"
            />
            <button
              className={actionClass}
              disabled={
                pending ||
                !libraryId ||
                !(performers[cluster.id] ?? cluster.performerId ?? '').trim()
              }
              onClick={() =>
                runTask('resolve-cluster', {
                  libraryId,
                  clusterId: cluster.id,
                  performerId: (performers[cluster.id] ?? cluster.performerId ?? '').trim(),
                  limit: 100,
                })
              }
            >{t`Propose performer for all faces`}</button>
          </div>
          {cluster.memberCount > 1 ? (
            <details className="text-xs text-pearl-400">
              <summary className="cursor-pointer py-2">{t`Split cluster`}</summary>
              <div className="space-y-2 pt-2">
                {cluster.memberCount >
                  (loadedMembers[cluster.id]?.items.length ?? cluster.members.length) &&
                (!loadedMembers[cluster.id] || loadedMembers[cluster.id].nextCursor) ? (
                  <button
                    className={quietActionClass}
                    disabled={pending}
                    onClick={() =>
                      operate(async () => {
                        const current = loadedMembers[cluster.id];
                        const page = await listPeopleClusterMembers(
                          cluster.id,
                          current?.nextCursor ?? ''
                        );
                        setLoadedMembers((state) => ({
                          ...state,
                          [cluster.id]: {
                            items: [
                              ...(state[cluster.id]?.items ?? cluster.members),
                              ...page.items,
                            ],
                            nextCursor: page.nextCursor,
                          },
                        }));
                        onNotice(t`Cluster member page loaded.`);
                      })
                    }
                  >
                    {loadedMembers[cluster.id] ? t`Load more members` : t`Load members for split`}
                  </button>
                ) : null}
                {(loadedMembers[cluster.id]?.items ?? cluster.members).map((member) => {
                  const key = `${cluster.id}:${member.imageId}:${member.detectionId}`;
                  return (
                    <label key={key} className="flex items-center justify-between gap-3">
                      <span className="truncate">
                        {member.imageId} · {member.detectionId}
                      </span>
                      <select
                        value={splitGroups[key] ?? ''}
                        onChange={(event) =>
                          setSplitGroups((current) => ({
                            ...current,
                            [key]: event.target.value as 'a' | 'b',
                          }))
                        }
                        aria-label={t`Split group for ${member.imageId}`}
                        className="min-h-[36px] rounded border border-noir-600 bg-noir-900 px-2"
                      >
                        <option value="">{t`Choose group`}</option>
                        <option value="a">{t`Group A`}</option>
                        <option value="b">{t`Group B`}</option>
                      </select>
                    </label>
                  );
                })}
                <button
                  className={quietActionClass}
                  disabled={pending}
                  onClick={() => split(cluster)}
                >{t`Split into groups`}</button>
              </div>
            </details>
          ) : null}
        </div>
      ))}
      <div className="flex flex-wrap gap-2">
        <button
          className={quietActionClass}
          disabled={pending || selected.length !== 2}
          onClick={() =>
            operate(() =>
              mutatePeopleClusters({ operation: 'keep-separate', clusterIds: selected })
            )
          }
        >{t`Keep selected separate`}</button>
        <button
          className={actionClass}
          disabled={pending || selected.length < 2 || selected.length > 20}
          onClick={() =>
            operate(() =>
              mutatePeopleClusters({
                operation: 'merge',
                clusterIds: selected,
                name: selectedRecords.map((item) => item.name).find(Boolean),
              })
            )
          }
        >{t`Merge selected`}</button>
      </div>
    </Section>
  );
};

interface ProtectedDataLifecyclePanelProps {
  pending: boolean;
  operate: (operation: () => Promise<unknown>) => void;
}

export const ProtectedDataLifecyclePanel: React.FC<ProtectedDataLifecyclePanelProps> = ({
  pending,
  operate,
}) => {
  const [restoreFile, setRestoreFile] = useState<File | null>(null);
  const [restoreConsent, setRestoreConsent] = useState(false);
  const [erasePhrase, setErasePhrase] = useState('');

  return (
    <Section
      title={t`Protected data lifecycle`}
      description={t`General Velvet backups intentionally exclude this plugin. Use an explicit protected export and store it according to your biometric-data policy.`}
    >
      <div className="flex flex-wrap gap-2">
        <a
          href={protectedPeopleExportURL}
          download
          className={quietActionClass}
        >{t`Download protected export`}</a>
        <label className={quietActionClass}>
          <span>{restoreFile ? restoreFile.name : t`Choose protected export`}</span>
          <input
            type="file"
            accept="application/zip,.zip"
            className="sr-only"
            onChange={(event) => {
              setRestoreFile(event.target.files?.[0] ?? null);
              setRestoreConsent(false);
            }}
          />
        </label>
      </div>
      <label className="flex items-start gap-2 text-xs text-pearl-400">
        <input
          type="checkbox"
          checked={restoreConsent}
          onChange={(event) => setRestoreConsent(event.target.checked)}
          className="mt-0.5"
        />
        <span>{t`I understand this replaces the plugin-owned biometric state for the installed version.`}</span>
      </label>
      <button
        className={actionClass}
        disabled={pending || !restoreFile || !restoreConsent}
        onClick={() => restoreFile && operate(() => restoreProtectedPeopleExport(restoreFile))}
      >{t`Restore protected export`}</button>
      <details className="border-t border-noir-700 pt-3">
        <summary className="cursor-pointer text-sm text-crimson-300">
          {t`Uninstall and erasure`}
        </summary>
        <div className="mt-3 space-y-3">
          <p className="text-xs leading-5 text-pearl-500">{t`Uninstalling with retained data permits a later reinstall. Permanent erasure deletes plugin state and the separate vector namespace; accepted manual Core relationships remain.`}</p>
          <button
            className={quietActionClass}
            disabled={pending}
            onClick={() => operate(() => uninstallPeopleIdentification(false))}
          >{t`Uninstall and retain protected data`}</button>
          <Field
            label={t`Type ERASE PEOPLE DATA to permanently delete biometric-derived data`}
            value={erasePhrase}
            onChange={setErasePhrase}
          />
          <button
            className="min-h-[44px] rounded-md bg-crimson-700 px-4 py-2 text-sm font-medium text-white disabled:opacity-40"
            disabled={pending || erasePhrase !== 'ERASE PEOPLE DATA'}
            onClick={() => operate(() => uninstallPeopleIdentification(true))}
          >{t`Permanently erase and uninstall`}</button>
        </div>
      </details>
    </Section>
  );
};
