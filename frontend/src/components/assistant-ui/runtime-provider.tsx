import {
  AssistantRuntimeProvider,
  useAui,
  useLocalRuntime,
  useRemoteThreadListRuntime,
} from '@assistant-ui/react'
import { useMemo, type PropsWithChildren } from 'react'

import { createBabyAgentChatModelAdapter } from './model-adapter'
import { babyAgentThreadListAdapter } from './thread-list-adapter'

function RuntimeRoot({ children }: PropsWithChildren) {
  const runtime = useRemoteThreadListRuntime({
    runtimeHook: function BabyAgentLocalRuntime() {
      const aui = useAui()
      const chatModel = useMemo(
        () =>
          createBabyAgentChatModelAdapter(async () => {
            const existing = aui.threadListItem().getState().remoteId
            if (existing) return existing
            const initialized = await aui.threadListItem().initialize()
            return initialized.remoteId
          }),
        [aui],
      )
      return useLocalRuntime(chatModel)
    },
    adapter: babyAgentThreadListAdapter,
  })

  return <AssistantRuntimeProvider runtime={runtime}>{children}</AssistantRuntimeProvider>
}

export function BabyAgentRuntimeProvider({ children }: PropsWithChildren) {
  return <RuntimeRoot>{children}</RuntimeRoot>
}
