import { Text } from '../../components/Text.tsx';
import type { Change } from './vote.ts';

export function ChangeList({ changes }: { changes: Change[] }) {
  return (
    <ul className="change-list">
      {changes.map((change) => (
        <li key={change.label}>
          {change.label}: was <Text>{change.before}</Text>, now <Text>{change.after}</Text>
        </li>
      ))}
    </ul>
  );
}
