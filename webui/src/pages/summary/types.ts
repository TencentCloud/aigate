export interface SummaryEntity {
  id: number;
  name: string;
  enabled: boolean;
  groupId: number;
  createdAt?: string;
  tokenQuotaRules: string;
  rpmLimit: number;
  tpmLimit: number;
  maxParallelRequests: number;
}

export interface SummaryCopy {
  backLabel: string;
  notFoundTitle: string;
  notFoundHint: string;
  rateLimitsTitle: string;
  rateHint: string;
  entityRuleSource: string;
  unlimitedPolicyHint: string;
}

export interface SummaryQuotaPayload {
  token_quota_rules: string;
  rpm_limit: number;
  tpm_limit: number;
  max_parallel_requests: number;
}

export type SaveSummaryQuota = (payload: SummaryQuotaPayload) => Promise<unknown>;