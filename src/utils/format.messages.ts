export const Messages = {
  index: (namespace: string, name: string, type?: string) =>
    `Could not finalize index ${name} on ${namespace}${type && type !== 'failed' ? ` (${type})` : ''}`,
  uniqueIndex: (namespace: string, name: string) => `Could not make index ${name} unique on ${namespace}`,
  notAvailable: '—',
  lessThanASecond: '<1s',
};
