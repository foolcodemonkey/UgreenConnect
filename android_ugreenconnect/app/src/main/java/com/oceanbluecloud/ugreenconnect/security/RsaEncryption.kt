package com.oceanbluecloud.ugreenconnect.security

import cn.hutool.crypto.SecureUtil
import cn.hutool.crypto.asymmetric.KeyType
import android.util.Base64
import java.security.KeyFactory
import java.security.spec.X509EncodedKeySpec
import javax.crypto.Cipher

object RsaEncryption {

    private const val PUBLIC_KEY =
        "MIGfMA0GCSqGSIb3DQEBAQUAA4GNADCBiQKBgQC0e4Fwtz9ccqdW/Kp7HQsCcd17bxH0aTW1Ed3c9OgUv3j0MtNBflX5uB+tSiiKFr1uPIf7vvIw7FlgrInS6bBlym3wQ462OFjLsCvpPw6lz9AoK5wI3m0WxJfvrkQe2YZ2VYE4jFi82SK1sd7N1R7CjjSBR2qMBcpKX6Q3leJYOwIDAQAB"

    fun encrypt(content: String): String {
        return encryptWithHutool(content)
    }

    fun encryptWithHutool(content: String): String {
        if (content.isEmpty()) {
            return ""
        }
        val rsa = SecureUtil.rsa(null, PUBLIC_KEY)
        return rsa.encryptBase64(content, KeyType.PublicKey)
    }

    fun encryptWithJca(content: String): String {
        if (content.isEmpty()) {
            return ""
        }
        val keyBytes = Base64.decode(PUBLIC_KEY, Base64.DEFAULT)
        val keySpec = X509EncodedKeySpec(keyBytes)
        val publicKey = KeyFactory.getInstance("RSA").generatePublic(keySpec)
        val cipher = Cipher.getInstance("RSA/ECB/PKCS1Padding")
        cipher.init(Cipher.ENCRYPT_MODE, publicKey)
        val encryptedBytes = cipher.doFinal(content.toByteArray(Charsets.UTF_8))
        return Base64.encodeToString(encryptedBytes, Base64.NO_WRAP)
    }
}
