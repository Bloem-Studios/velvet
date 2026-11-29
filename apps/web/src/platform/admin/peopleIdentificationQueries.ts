import { infiniteQueryOptions, queryOptions } from '@tanstack/react-query';

import { queryKeys } from '../query/keys';
import { defineAdminMutation } from './adminMutation';
import {
  getPeopleIdentificationStatus,
  getPeopleInstallation,
  listPeopleClusters,
  listPeopleEvidence,
  listPeopleOperationalJobs,
  listPeopleReviews,
  listProviderPortraitCandidates,
  listRelationshipProposals,
} from './peopleIdentificationApi';

// The plugin's reads fail fast: an unavailable plugin is a state to show, not to retry.

export const peopleInstallationQuery = () =>
  queryOptions({
    queryKey: queryKeys.peopleInstallation(),
    queryFn: getPeopleInstallation,
    retry: false,
  });

export const peopleStatusQuery = () =>
  queryOptions({
    queryKey: queryKeys.peopleStatus(),
    queryFn: getPeopleIdentificationStatus,
    retry: false,
  });

const cursorPaging = {
  initialPageParam: '' as string,
  getNextPageParam: (page: { nextCursor?: string | null }) => page.nextCursor || undefined,
  retry: false,
};

export const peopleClustersQuery = () =>
  infiniteQueryOptions({
    queryKey: queryKeys.peopleClusters(),
    queryFn: ({ pageParam }) => listPeopleClusters(pageParam),
    ...cursorPaging,
  });

export const peopleEvidenceQuery = () =>
  infiniteQueryOptions({
    queryKey: queryKeys.peopleEvidence(),
    queryFn: ({ pageParam }) => listPeopleEvidence(pageParam),
    ...cursorPaging,
  });

export const peopleReviewsQuery = () =>
  infiniteQueryOptions({
    queryKey: queryKeys.peopleReviews(),
    queryFn: ({ pageParam }) => listPeopleReviews(pageParam),
    ...cursorPaging,
  });

export const peopleProposalsQuery = (libraryId: string) =>
  infiniteQueryOptions({
    queryKey: queryKeys.peopleProposals(libraryId),
    queryFn: ({ pageParam }) => listRelationshipProposals(libraryId, pageParam),
    ...cursorPaging,
  });

export const peoplePortraitsQuery = (libraryId: string) =>
  infiniteQueryOptions({
    queryKey: queryKeys.peoplePortraits(libraryId),
    queryFn: ({ pageParam }) => listProviderPortraitCandidates(libraryId, pageParam),
    ...cursorPaging,
  });

const ACTIVE_JOB_STATUSES = new Set(['queued', 'running', 'cancelling']);

/** Polls while any plugin job is still active. */
export const peopleJobsQuery = (libraryId: string) =>
  queryOptions({
    queryKey: queryKeys.peopleJobs(libraryId),
    queryFn: () => listPeopleOperationalJobs(libraryId),
    retry: false,
    refetchInterval: (query) =>
      query.state.data?.some((job) => ACTIVE_JOB_STATUSES.has(job.status)) ? 2_000 : false,
  });

/**
 * Runs one plugin operation (activation, policy, review, task). Any of them can change every
 * people read, so all of them refresh before the operation counts as done.
 */
export const peopleOperationMutation = defineAdminMutation({
  mutationFn: (operation: () => Promise<unknown>) => operation(),
  onSuccess: (client) =>
    client.invalidateQueries({ queryKey: queryKeys.peopleIdentificationRoot() }),
});
