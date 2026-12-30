param(
  [string]$TargetHost = "internetdb.shodan.io",
  [int]$Port = 443,
  [string]$OutFile = "certs/corp-root-ca.crt"
)

$ErrorActionPreference = "Stop"

$tcp = New-Object System.Net.Sockets.TcpClient($TargetHost, $Port)
try {
  $callback = { param($sender, $cert, $chain, $errors) return $true }
  $ssl = New-Object System.Net.Security.SslStream($tcp.GetStream(), $false, $callback)
  try {
    $ssl.AuthenticateAsClient($TargetHost)
    $remoteCert = New-Object System.Security.Cryptography.X509Certificates.X509Certificate2($ssl.RemoteCertificate)
  } finally {
    $ssl.Dispose()
  }
} finally {
  $tcp.Dispose()
}

$chain = New-Object System.Security.Cryptography.X509Certificates.X509Chain
$chain.ChainPolicy.RevocationMode = [System.Security.Cryptography.X509Certificates.X509RevocationMode]::NoCheck
[void]$chain.Build($remoteCert)

$root = $chain.ChainElements[$chain.ChainElements.Count - 1].Certificate
if (-not $root) {
  throw "Could not resolve root CA certificate for $TargetHost"
}

$pem = "-----BEGIN CERTIFICATE-----`n" +
  [Convert]::ToBase64String($root.Export([System.Security.Cryptography.X509Certificates.X509ContentType]::Cert), [Base64FormattingOptions]::InsertLineBreaks) +
  "`n-----END CERTIFICATE-----`n"

$dir = Split-Path -Parent $OutFile
if ($dir -and -not (Test-Path $dir)) {
  New-Item -ItemType Directory -Path $dir -Force | Out-Null
}
[System.IO.File]::WriteAllText((Join-Path (Get-Location) $OutFile), $pem.Replace("`r`n", "`n"), (New-Object System.Text.UTF8Encoding($false)))

Write-Host "Exported root CA to $OutFile"
Write-Host "Subject: $($root.Subject)"
Write-Host "Issuer:  $($root.Issuer)"
Write-Host "Thumbprint: $($root.Thumbprint)"
