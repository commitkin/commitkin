require "test_helper"
require "zlib"

class GoProxyClientTest < ActiveSupport::TestCase
  test "escapes uppercase module paths and rejects path traversal" do
    assert_equal "github.com/!azure/azure-sdk-for-go", GoProxyClient.escape_module_path("github.com/Azure/azure-sdk-for-go")
    assert_raises(GoProxyClient::Error) { GoProxyClient.escape_module_path("github.com/acme/../secret") }
  end

  test "resolves direct github paths, proxy .info origins, and ?go-get=1 vanity meta tags" do
    client = GoProxyClient.new(dns_resolver: ->(_host) { [ "93.184.216.34" ] })

    assert_equal({ repository: "spf13/cobra", source: "github_path" }, client.resolve_vanity_repo("github.com/Spf13/Cobra/v2", "v2.0.0"))

    stub_request(:get, "https://proxy.golang.org/go.uber.org/zap/@v/v1.27.0.info")
      .to_return_json(body: { Version: "v1.27.0", Origin: { VCS: "git", URL: "https://github.com/uber-go/zap" } })
    assert_equal({ repository: "uber-go/zap", source: "proxy_origin" }, client.resolve_vanity_repo("go.uber.org/zap", "v1.27.0"))

    stub_request(:get, "https://proxy.golang.org/k8s.io/client-go/@v/v0.30.0.info").to_return(status: 404)
    stub_request(:get, "https://k8s.io/client-go?go-get=1")
      .to_return(status: 200, body: %(<meta name="go-import" content="k8s.io/client-go git https://github.com/kubernetes/client-go.git">))
    assert_equal({ repository: "kubernetes/client-go", source: "go_get_meta" }, client.resolve_vanity_repo("k8s.io/client-go", "v0.30.0"))
  end

  test "blocks SSRF private/loopback/metadata IPs and disallowed vanity hosts" do
    %w[127.0.0.1 10.0.0.1 172.16.0.1 192.168.1.5 169.254.169.254 100.64.0.1 ::1 fc00::1 fe80::1].each do |ip|
      assert_not GoProxyClient.public_ip?(ip), "expected #{ip} to be rejected"
    end
    assert GoProxyClient.public_ip?("8.8.8.8")
    assert GoProxyClient.public_ip?("2606:4700:4700::1111")

    %w[localhost foo.localhost 169.254.169.254 metadata.google.internal nodot].each do |host|
      assert_not GoProxyClient.valid_vanity_host?(host), "expected #{host} to be rejected"
    end

    client = GoProxyClient.new(dns_resolver: ->(_host) { [ "169.254.169.254" ] })
    stub_request(:get, "https://proxy.golang.org/evil.example/pkg/@v/v1.0.0.info").to_return(status: 404)
    assert_nil client.resolve_vanity_repo("evil.example/pkg", "v1.0.0")
  end

  test "fetches only go.mod and non-vendor *.go files from >2 MiB ZIP via HTTP Range CD" do
    prefix = "github.com/acme/big@v1.0.0/"
    big_asset = ("X" * (2_500 * 1024)).b
    zip_data = build_zip(prefix, {
      "go.mod" => "module github.com/acme/big\n\ngo 1.24\n",
      "main.go" => "package main\nfunc main() {}\n",
      "vendor/dep/dep.go" => "package dep\n",
      "testdata/fixture.go" => "package testdata\n",
      "nested/go.mod" => "module github.com/acme/big/nested\n",
      "nested/sub.go" => "package nested\n",
      "assets/blob.bin" => big_asset
    })
    assert_operator zip_data.bytesize, :>, GoProxyClient::FULL_GET_THRESHOLD

    url = "https://proxy.golang.org/github.com/acme/big/@v/v1.0.0.zip"
    stub_request(:head, url)
      .to_return(status: 200, headers: { "Content-Length" => zip_data.bytesize.to_s, "Accept-Ranges" => "bytes" })
    stub_request(:get, url).to_return do |request|
      range = request.headers["Range"].to_s
      lo, hi = range.delete_prefix("bytes=").split("-").map(&:to_i)
      chunk = zip_data.byteslice(lo, hi - lo + 1)
      {
        status: 206,
        headers: { "Content-Range" => "bytes #{lo}-#{hi}/#{zip_data.bytesize}", "Content-Length" => chunk.bytesize.to_s },
        body: chunk
      }
    end

    sources = GoProxyClient.new.fetch_module_sources("github.com/acme/big", "v1.0.0")

    assert sources.stats[:used_range_cd]
    assert_operator sources.stats[:bytes_transferred], :<, zip_data.bytesize / 2
    assert_includes sources.go_mod, "module github.com/acme/big"
    assert_equal [ "main.go" ], sources.files.keys
  end

  test "rejects redirects to disallowed hosts on proxy fetches" do
    url = "https://proxy.golang.org/github.com/acme/app/@latest"
    stub_request(:get, url).to_return(status: 302, headers: { "Location" => "https://evil.example.com/latest" })

    assert_nil GoProxyClient.new.latest_version("github.com/acme/app")
  end

  private

  def build_zip(prefix, files)
    local_parts = "".b
    cd_parts = "".b
    count = 0

    files.each do |name, raw_content|
      full_name = "#{prefix}#{name}".b
      content = raw_content.b
      crc = Zlib.crc32(content)
      if name.end_with?(".bin")
        method = 0
        compressed = content
      else
        method = 8
        deflater = Zlib::Deflate.new(Zlib::DEFAULT_COMPRESSION, -Zlib::MAX_WBITS)
        compressed = deflater.deflate(content, Zlib::FINISH)
        deflater.close
      end
      offset = local_parts.bytesize

      local_parts << [
        "PK\x03\x04".b, 20, 0, method, 0, 0, crc, compressed.bytesize, content.bytesize, full_name.bytesize, 0
      ].pack("a4vvvvvVVVvv") << full_name << compressed

      cd_parts << [
        "PK\x01\x02".b, 0x0314, 20, 0, method, 0, 0, crc, compressed.bytesize, content.bytesize,
        full_name.bytesize, 0, 0, 0, 0, (0o100644 << 16), offset
      ].pack("a4vvvvvvVVVvvvvvVV") << full_name
      count += 1
    end

    cd_offset = local_parts.bytesize
    eocd = [
      "PK\x05\x06".b, 0, 0, count, count, cd_parts.bytesize, cd_offset, 0
    ].pack("a4vvvvVVv")
    local_parts + cd_parts + eocd
  end
end
