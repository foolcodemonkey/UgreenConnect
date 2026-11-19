package com.oceanbluecloud.ugreenconnect.vpn

import android.content.Context
import com.alibaba.fastjson.JSON
import com.alibaba.fastjson.JSONArray
import com.alibaba.fastjson.JSONObject
import java.io.File

data class UgreenConnectDataplaneSpec(
    val version: Long = 0L,
    val hash: String = "",
    val runtimeConfig: RuntimeConfig = RuntimeConfig(),
    val vpnSpec: VpnSpec = VpnSpec(),
    val tunAttachSpec: TunAttachSpec = TunAttachSpec()
) {
    data class RuntimeConfig(
        val accelerationReady: Boolean = false,
        val routeTableReady: Boolean = false,
        val lastPushConfigType: String? = null,
        val lastNEL: String? = null,
        val configPath: String? = null
    )

    data class VpnSpec(
        val sessionName: String = "UgreenConnect",
        val mtu: Int = 1400,
        val ipv4Address: String = "198.18.0.1",
        val ipv4PrefixLength: Int = 30,
        val ipv6Address: String? = null,
        val ipv6PrefixLength: Int = 0,
        val routes: List<RouteSpec> = listOf(
            RouteSpec(address = "0.0.0.0", prefixLength = 0),
            RouteSpec(address = "198.18.0.2", prefixLength = 32)
        ),
        val dnsServers: List<String> = listOf("198.18.0.2"),
        val allowIpv6: Boolean = false,
        val allowBypass: Boolean = false,
        val accessControlMode: String = "disallow",
        val allowedPackages: List<String> = emptyList(),
        val disallowedPackages: List<String> = emptyList(),
        val metered: Boolean = false,
        val blocking: Boolean = false
    )

    data class RouteSpec(
        val address: String = "",
        val prefixLength: Int = 0
    )

    data class TunAttachSpec(
        val fd: Int = 0,
        val stack: String = "system",
        val gateway: String = "198.18.0.1",
        val portal: String? = "198.18.0.2",
        val dns: List<String> = listOf("198.18.0.2"),
        val hijackDns: List<String> = listOf("any:53"),
        val allowIpv6: Boolean = false,
        val markSocketCapability: Boolean = true,
        val querySocketUidCapability: Boolean = false,
        val protectSocketName: String? = "ugreenconnect_vpn_protect",
        val querySocketUidSocketName: String? = "ugreenconnect_vpn_owner_uid"
    )

    fun tunnelIdentityKey(): String {
        val normalizedHash = hash.trim()
        if (normalizedHash.isNotEmpty()) {
            return normalizedHash
        }
        return JSON.toJSONString(
            JSONObject().apply {
                put("vpnSpec", vpnSpec)
                put("tunAttachSpec", tunAttachSpec)
            }
        )
    }
}

object UgreenConnectDataplaneSpecStore {
    const val SPEC_FILE_NAME = "dataplane-spec.json"
    private const val SPEC_DIR_RELATIVE = "ugreenconnect/runtime"

    fun load(context: Context): Result<UgreenConnectDataplaneSpec> {
        return runCatching {
            val file = specFile(context)
            require(file.isFile) { "Missing dataplane spec: ${file.absolutePath}" }
            val root = JSON.parseObject(file.readText(), JSONObject::class.java)
                ?: error("Invalid dataplane spec JSON")
            parseSpec(root)
        }
    }

    fun specDirectory(context: Context): File = File(context.filesDir, SPEC_DIR_RELATIVE)

    fun specFile(context: Context): File = File(specDirectory(context), SPEC_FILE_NAME)

    private fun parseSpec(root: JSONObject): UgreenConnectDataplaneSpec {
        val runtime = root.getJSONObject("runtimeConfig") ?: JSONObject()
        val vpn = root.getJSONObject("vpnSpec") ?: JSONObject()
        val tun = root.getJSONObject("tunAttachSpec") ?: JSONObject()

        return UgreenConnectDataplaneSpec(
            version = root.getLongValue("version"),
            hash = root.getString("hash") ?: "",
            runtimeConfig = UgreenConnectDataplaneSpec.RuntimeConfig(
                accelerationReady = runtime.getBooleanValue("accelerationReady"),
                routeTableReady = runtime.getBooleanValue("routeTableReady"),
                lastPushConfigType = runtime.getString("lastPushConfigType"),
                lastNEL = runtime.getString("lastNEL"),
                configPath = runtime.getString("configPath")
            ),
            vpnSpec = UgreenConnectDataplaneSpec.VpnSpec(
                sessionName = vpn.getString("sessionName") ?: "UgreenConnect",
                mtu = vpn.getIntValue("mtu").takeIf { it > 0 } ?: 1400,
                ipv4Address = vpn.getString("ipv4Address") ?: "198.18.0.1",
                ipv4PrefixLength = vpn.getIntValue("ipv4PrefixLength").takeIf { it > 0 } ?: 30,
                ipv6Address = vpn.getString("ipv6Address"),
                ipv6PrefixLength = vpn.getIntValue("ipv6PrefixLength"),
                routes = parseRoutes(vpn.getJSONArray("routes")),
                dnsServers = parseStringList(vpn.getJSONArray("dnsServers"), listOf("198.18.0.2")),
                allowIpv6 = vpn.getBooleanValue("allowIpv6"),
                allowBypass = vpn.getBooleanValue("allowBypass"),
                accessControlMode = vpn.getString("accessControlMode") ?: "disallow",
                allowedPackages = parseStringList(vpn.getJSONArray("allowedPackages")),
                disallowedPackages = parseStringList(vpn.getJSONArray("disallowedPackages")),
                metered = vpn.getBooleanValue("metered"),
                blocking = vpn.getBooleanValue("blocking")
            ),
            tunAttachSpec = UgreenConnectDataplaneSpec.TunAttachSpec(
                fd = tun.getIntValue("fd"),
                stack = tun.getString("stack") ?: "system",
                gateway = tun.getString("gateway") ?: "198.18.0.1",
                portal = tun.getString("portal") ?: "198.18.0.2",
                dns = parseStringList(tun.getJSONArray("dns"), listOf("198.18.0.2")),
                hijackDns = parseStringList(tun.getJSONArray("hijackDns"), listOf("any:53")),
                allowIpv6 = tun.getBooleanValue("allowIpv6"),
                markSocketCapability = tun.getBooleanValue("markSocketCapability"),
                querySocketUidCapability = tun.getBooleanValue("querySocketUidCapability"),
                protectSocketName = tun.getString("protectSocketName") ?: "ugreenconnect_vpn_protect",
                querySocketUidSocketName = tun.getString("querySocketUidSocketName") ?: "ugreenconnect_vpn_owner_uid"
            )
        )
    }

    private fun parseRoutes(routes: JSONArray?): List<UgreenConnectDataplaneSpec.RouteSpec> {
        if (routes == null || routes.isEmpty()) {
            return listOf(UgreenConnectDataplaneSpec.RouteSpec(address = "0.0.0.0", prefixLength = 0))
        }
        return routes.mapNotNull { item ->
            val route = item as? JSONObject ?: return@mapNotNull null
            UgreenConnectDataplaneSpec.RouteSpec(
                address = route.getString("address") ?: return@mapNotNull null,
                prefixLength = route.getIntValue("prefixLength")
            )
        }
    }

    private fun parseStringList(values: JSONArray?, fallback: List<String> = emptyList()): List<String> {
        if (values == null || values.isEmpty()) {
            return fallback
        }
        val parsed = values.mapNotNull { it?.toString()?.takeIf(String::isNotBlank) }
        return if (parsed.isEmpty()) fallback else parsed
    }
}
