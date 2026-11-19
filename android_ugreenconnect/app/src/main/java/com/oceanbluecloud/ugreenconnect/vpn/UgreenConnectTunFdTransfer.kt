package com.oceanbluecloud.ugreenconnect.vpn

import android.net.LocalSocket
import android.net.LocalSocketAddress
import android.os.Build
import android.os.ParcelFileDescriptor
import android.util.Log
import java.io.File
import java.io.FileDescriptor

/**
 * 将 [UgreenConnectVpn] 建立的 TUN fd 通过 Unix socket + SCM_RIGHTS 交给 Host 进程。
 * 与 Host 侧 `tun-fd.sock` 监听器配对（见 ugreen-connect-server `tun_fd_android.go`）。
 */
object UgreenConnectTunFdTransfer {

    private const val TAG = "UgreenConnectTunFd"
    private const val SOCKET_RELATIVE = "ugreenconnect/runtime/tun-fd.sock"
    private const val ACK_TIMEOUT_MS = 5_000

    fun sendTunFd(filesDir: File): Boolean {
        val tunFd = UgreenConnectVpn.getTunFd()
        if (tunFd < 0) {
            Log.w(TAG, "no tun fd to send")
            return false
        }
        val socketPath = File(filesDir, SOCKET_RELATIVE).absolutePath
        val socket = LocalSocket()
        return try {
            socket.connect(
                LocalSocketAddress(socketPath, LocalSocketAddress.Namespace.FILESYSTEM)
            )
            val payload = byteArrayOf('T'.code.toByte())
            setFileDescriptorsForSend(socket, arrayOf(ParcelFileDescriptor.fromFd(tunFd).fileDescriptor))
            socket.outputStream.write(payload)
            socket.outputStream.flush()
            socket.soTimeout = ACK_TIMEOUT_MS
            val ack = socket.inputStream.read()
            if (ack != 0) {
                Log.w(TAG, "host tun-fd ack=$ack")
                false
            } else {
                Log.i(TAG, "tun fd sent to host via $socketPath")
                true
            }
        } catch (throwable: Throwable) {
            Log.e(TAG, "send tun fd failed: ${throwable.message}", throwable)
            false
        } finally {
            runCatching { socket.close() }
        }
    }

    private fun setFileDescriptorsForSend(socket: LocalSocket, fds: Array<FileDescriptor>) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            socket.setFileDescriptorsForSend(fds)
            return
        }
        val method = LocalSocket::class.java.getMethod(
            "setFileDescriptorsForSend",
            Array<FileDescriptor>::class.java
        )
        method.invoke(socket, fds as Any)
    }
}
