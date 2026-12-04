import type { ToolViewProps } from '../registry';
import { SharesWorkbench } from './SharesWorkbench';
import { ReceivesWorkbench } from './ReceivesWorkbench';

export default function FileTransferView(props: ToolViewProps) {
  if (props.routeHash === 'receives') {
    return <ReceivesWorkbench {...props} />;
  }
  return <SharesWorkbench {...props} />;
}
