package com.oceanbluecloud.ugreenconnect.network.api

import android.util.Log
import com.oceanbluecloud.ugreenconnect.network.shouldInvalidateSession
import com.oceanbluecloud.ugreenconnect.runtime.android.AndroidHostAuth
import com.oceanbluecloud.ugreenconnect.storage.AuthStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

object HeartbeatManager {

    private const val TAG = "HeartbeatManager"
    private const val HEARTBEAT_INTERVAL_MILLIS = 10_000L

    // 作用
    // 1. 定期发送心跳请求，保持会话活跃，防止过期。
    // 2. 在心跳请求失败时，通知应用会话无效，触发用户重新登录。
    /**
     * CoroutineScope是一个协程的上下文环境，负责管理协程的生命周期和调度。
     * Job通常会 向上取消：父 Job 失败，兄弟子协程也会被取消
     * SupervisorJob是一个特殊的 Job，它允许子协程独立失败而不影响其他子协程或父协程的执行。这意味着如果一个子协程失败了，其他子协程仍然可以继续运行，而不会被取消。
     * Dispatchers.IO是一个协程调度器，专门用于执行阻塞的IO操作，如网络请求、文件读写等。它使用一个共享的线程池来处理这些操作，以避免阻塞主线程。
     * **/
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    /**
     * MutableSharedFlow可读可写
     * SharedFlow只读
       extraBufferCapacity参数指定了SharedFlow的额外缓冲区容量。当SharedFlow的缓冲区已满时，如果有新的值被发出，extraBufferCapacity允许这些值被暂时存储在额外的缓冲区中，而不会丢失。这对于处理高频率事件或短时间内大量事件的情况非常有用，可以防止数据丢失。
     * **/
    private val _events = MutableSharedFlow<HeartbeatEvent>(extraBufferCapacity = 1)

    @Volatile
    private var heartbeatJob: Job? = null

    // SharedFlow是一种特殊的流，它允许多个订阅者同时收集数据，并且可以在没有订阅者的情况下发出数据。它适用于事件总线、状态管理等场景，可以实现跨组件通信。
    val events: SharedFlow<HeartbeatEvent> = _events.asSharedFlow()

    fun start() {
        if (heartbeatJob?.isActive == true || !AuthStore.isLoggedIn()) {
            return
        }

        heartbeatJob = scope.launch {
            try {
                while (isActive) {
                    val heartbeatResult = AndroidHostAuth.heartbeat()
                    if (!heartbeatResult.success) {
                        val failure = com.oceanbluecloud.ugreenconnect.network.ApiResult.Failure(
                            code = heartbeatResult.code,
                            message = heartbeatResult.message,
                            throwable = heartbeatResult.cause
                        )
                        if (failure.shouldInvalidateSession()) {
                            _events.emit(
                                HeartbeatEvent.SessionInvalid(
                                    heartbeatResult.message
                                )
                            )
                            break
                        }
                        Log.w(
                            TAG,
                            "heartbeat transient failure, keep session: ${heartbeatResult.message}"
                        )
                    }

                    delay(HEARTBEAT_INTERVAL_MILLIS)
                }
            } finally {
                heartbeatJob = null
            }
        }
    }

    fun stop() {
        heartbeatJob?.cancel()
        heartbeatJob = null
    }
}

// HeartbeatEvent是一个密封接口，表示心跳事件的类型。它有一个实现类SessionInvalid，表示会话无效事件，包含一个消息字段，用于描述无效的原因。
sealed interface HeartbeatEvent {
    data class SessionInvalid(
        val message: String
    ) : HeartbeatEvent
}
