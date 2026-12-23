import { apiUrl } from '../utils/api'
import { apiFetch } from '../utils/authClient'
import { fromUnknownError, readSafeErrorMessage } from '../utils/error'

type Props = {
    teamID: string
    memberID: string
    memberName: string
    isCaptain: boolean
    isProcessing: boolean
    setIsProcessing: (pending: boolean) => void
    setMessage: (message: { type: string; text: string }) => void
    onChanged: () => void
}

export default function TeamCaptainTransferButton({
    teamID, memberID, memberName, isCaptain, isProcessing, setIsProcessing, setMessage, onChanged,
}: Props) {
    const transfer = async () => {
        if (!window.confirm(`将 ${memberName} 设为队长？当前邀请码将失效。`)) return
        setIsProcessing(true)
        try {
            const response = await apiFetch(apiUrl(`/api/teams/${teamID}/leader`), {
                method: 'PUT',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ user_id: memberID }),
            })
            if (response.ok) {
                setMessage({ type: 'success', text: `${memberName} 已成为队长` })
                await onChanged()
            } else {
                setMessage({ type: 'error', text: await readSafeErrorMessage(response, '更换队长失败') })
            }
        } catch (error) {
            setMessage({ type: 'error', text: fromUnknownError(error, '更换队长失败') })
        } finally {
            setIsProcessing(false)
        }
    }

    return (
        <button type="button" disabled={isProcessing} onClick={transfer} className="mt-1 text-xs font-semibold text-blue-700">
            {isCaptain ? '转让队长' : '设为队长'}
        </button>
    )
}
