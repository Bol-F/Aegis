import type { AgentStatus as Status } from '../../api/types.ts';
import { Icon } from '../../components/Icon.tsx';

/** Whether Aegis answers this agent at all. */
export function AgentStatus({ status }: { status: Status }) {
  const active = status === 'active';
  return (
    <strong className="agent-status" data-active={active}>
      <Icon name={active ? 'connected' : 'deny'} />
      {active ? 'Active' : 'Disabled'}
    </strong>
  );
}
