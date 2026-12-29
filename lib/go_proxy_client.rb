require "ipaddr"
require "net/http"
require "openssl"
require "pathname"
require "resolv"
require "uri"
require "zlib"

class GoProxyClient
  Error = Class.new(StandardError)

  DEFAULT_PROXY_HOST = "https://proxy.golang.org"
  ALLOWED_PROXY_HOSTS = %w[proxy.golang.org storage.googleapis.com].freeze
  USER_AGENT = "Commitkin"

  GO_SOURCE_CAP = 6 * 1024 * 1024
  SINGLE_FILE_CAP = 1 * 1024 * 1024
  FULL_GET_THRESHOLD = 2 * 1024 * 1024
  TAIL_BYTES = 65_536
  RANGE_MERGE_GAP = 32 * 1024
  MAX_RANGE_SPAN = 1536 * 1024
  MAX_CD_ENTRIES = 50_000
  MAX_CD_BYTES = 16 * 1024 * 1024
  MAX_NON_RANGE_ZIP = 25 * 1024 * 1024
  VANITY_MAX_BYTES = 32 * 1024
  MAX_REDIRECTS = 4
  MAX_VANITY_REDIRECTS = 2

  GITHUB_PATH = %r{\Agithub\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)(?:/.*)?\z}
  GITHUB_URL = %r{\Ahttps://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+?)(?:\.git)?/?\z}
  VERSION_PATTERN = /\Av[0-9A-Za-z.+~-]+\z/
  MODULE_PATH_CHARS = %r{\A[A-Za-z0-9.+_~/-]+\z}

  BLOCKED_CIDRS = %w[
    0.0.0.0/8
    10.0.0.0/8
    100.64.0.0/10
    127.0.0.0/8
    169.254.0.0/16
    172.16.0.0/12
    192.0.0.0/24
    192.0.2.0/24
    192.168.0.0/16
    198.18.0.0/15
    198.51.100.0/24
    203.0.113.0/24
    224.0.0.0/4
    240.0.0.0/4
    ::/128
    ::1/128
    100::/64
    2001:db8::/32
    fc00::/7
    fe80::/10
    ff00::/8
  ].map { IPAddr.new(it) }.freeze

  CDEntry = Data.define(:filename, :compress_type, :comp_size, :uncomp_size, :local_header_offset, :external_attr)
  ModuleSources = Data.define(:go_mod, :files, :stats)

  def self.escape_module_path(module_path)
    segments = module_path.to_s.split("/", -1)
    if !MODULE_PATH_CHARS.match?(module_path.to_s) || segments.any? { it.empty? || it == "." || it == ".." }
      raise Error, "invalid module path: #{module_path}"
    end

    module_path.gsub(/[A-Z]/) { "!#{it.downcase}" }
  end

  def self.public_ip?(address)
    ip = IPAddr.new(address.to_s)
    ip = ip.native if ip.ipv4_mapped?
    BLOCKED_CIDRS.none? { it.include?(ip) }
  rescue IPAddr::InvalidAddressError
    false
  end

  def self.valid_vanity_host?(host)
    normalized = host.to_s.downcase.strip
    return false if normalized.empty? || normalized.include?(":") || !normalized.include?(".")
    return false if normalized == "localhost" || normalized.end_with?(".localhost", ".local", ".internal")
    return false if (IPAddr.new(normalized) rescue nil)

    normalized.split(".").all? do |label|
      label.length.between?(1, 63) && label.match?(/\A[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\z/)
    end
  end

  def self.parse_go_import_meta(module_path, html)
    html.to_s.scan(/<meta\b[^>]*>/im).first(64).each do |tag|
      attrs = {}
      tag.scan(/([a-zA-Z0-9_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)')/) do |k, v1, v2|
        attrs[k.downcase] = (v1 || v2).to_s.strip
      end
      next unless attrs["name"]&.downcase == "go-import" && attrs["content"].present?

      prefix, vcs, repo_url = attrs["content"].split(/\s+/, 3)
      next unless vcs == "git" && prefix.present? && repo_url.present?

      clean_prefix = prefix.chomp("/")
      next unless module_path == clean_prefix || module_path.start_with?("#{clean_prefix}/")

      match = GITHUB_URL.match(repo_url.strip)
      return match[1].downcase if match
    end
    nil
  end

  def initialize(proxy_host: DEFAULT_PROXY_HOST, allowed_hosts: ALLOWED_PROXY_HOSTS, dns_resolver: Resolv.method(:getaddresses), timeout: 12)
    @proxy_host = proxy_host.chomp("/")
    @allowed_hosts = (allowed_hosts + [ URI.parse(@proxy_host).host ]).compact.map(&:downcase).uniq
    @dns_resolver = dns_resolver
    @timeout = timeout
  end

  def latest_version(module_path)
    url = "#{@proxy_host}/#{self.class.escape_module_path(module_path)}/@latest"
    status, _headers, body = allowed_request(:get, url, max_bytes: 64 * 1024)
    return nil unless status == 200

    JSON.parse(body)["Version"].presence
  rescue Error, Faraday::Error, JSON::ParserError
    nil
  end

  def module_info(module_path, version)
    url = proxy_url(module_path, version, ".info")
    status, _headers, body = allowed_request(:get, url, max_bytes: 64 * 1024)
    return nil unless status == 200

    JSON.parse(body)
  rescue Error, Faraday::Error, JSON::ParserError
    nil
  end

  def resolve_vanity_repo(module_path, version = nil)
    if (match = GITHUB_PATH.match(module_path.to_s))
      return { repository: match[1].downcase, source: "github_path" }
    end

    if version.present? && (info = module_info(module_path, version))
      origin_url = info.dig("Origin", "URL").to_s
      if (match = GITHUB_URL.match(origin_url))
        return { repository: match[1].downcase, source: "proxy_origin" }
      end
    end

    host, path_part = module_path.to_s.split("/", 2)
    return nil unless host.present? && path_part.present? && self.class.valid_vanity_host?(host)

    html = fetch_vanity_html("https://#{host}/#{path_part}?go-get=1")
    return nil unless html

    repo = self.class.parse_go_import_meta(module_path, html)
    { repository: repo, source: "go_get_meta" } if repo
  end

  def fetch_module_sources(module_path, version)
    url = proxy_url(module_path, version, ".zip")
    prefix = "#{module_path}@#{version}/"
    stats = { zip_bytes_total: 0, bytes_transferred: 0, range_requests: 0, used_range_cd: false, go_files: 0 }

    status, headers, _body, final_url = allowed_request(:head, url, max_bytes: 0)
    raise Error, "proxy HEAD returned HTTP #{status}" unless status == 200

    total_size = headers["content-length"].to_i
    stats[:zip_bytes_total] = total_size

    if total_size.positive? && total_size <= FULL_GET_THRESHOLD
      st, _hdrs, data = allowed_request(:get, final_url, max_bytes: FULL_GET_THRESHOLD)
      raise Error, "proxy GET returned HTTP #{st}" unless st == 200

      stats[:bytes_transferred] += data.bytesize
      return extract_from_full_zip(data, prefix, stats)
    end

    range_header = total_size.positive? ? "bytes=#{[ total_size - TAIL_BYTES, 0 ].max}-#{total_size - 1}" : "bytes=-#{TAIL_BYTES}"
    st, rhdrs, tail, final_url = allowed_request(:get, final_url, headers: { "Range" => range_header }, max_bytes: MAX_NON_RANGE_ZIP)
    stats[:range_requests] += 1
    stats[:bytes_transferred] += tail.bytesize

    return extract_from_full_zip(tail, prefix, stats) if st == 200
    raise Error, "proxy Range tail returned HTTP #{st}" unless st == 206

    if total_size.zero?
      match = %r{/(\d+)\z}.match(rhdrs["content-range"].to_s)
      raise Error, "missing Content-Range total size" unless match

      total_size = match[1].to_i
      stats[:zip_bytes_total] = total_size
    end

    stats[:used_range_cd] = true
    cd_offset, cd_size = parse_eocd_range(tail, total_size)

    actual_tail_start = total_size - tail.bytesize
    cd_bytes = if cd_offset >= actual_tail_start && cd_offset + cd_size <= total_size
      tail.byteslice(cd_offset - actual_tail_start, cd_size)
    else
      st, _h, chunk = allowed_request(:get, final_url, headers: { "Range" => "bytes=#{cd_offset}-#{cd_offset + cd_size - 1}" }, max_bytes: MAX_CD_BYTES)
      stats[:range_requests] += 1
      stats[:bytes_transferred] += chunk.bytesize
      raise Error, "proxy Range CD returned HTTP #{st}" unless st == 206

      chunk
    end

    entries = parse_central_directory(cd_bytes)
    selected = filter_go_entries(entries, prefix)
    raise Error, "no Go source files found in archive" if selected.empty?

    raw_files = fetch_selected_spans(final_url, entries, selected, cd_offset, stats)
    build_module_sources(raw_files, stats)
  end

  def parse_eocd_range(tail, total_size)
    eocd_pos = tail.rindex("PK\x05\x06".b)
    raise Error, "missing ZIP EOCD" if eocd_pos.nil? || tail.bytesize - eocd_pos < 22

    cd_size, cd_offset = tail.byteslice(eocd_pos + 12, 8).unpack("VV")
    if cd_size == 0xFFFFFFFF || cd_offset == 0xFFFFFFFF
      loc_pos = tail.rindex("PK\x06\x07".b, eocd_pos)
      raise Error, "missing ZIP64 EOCD locator" if loc_pos.nil? || eocd_pos - loc_pos < 20

      z64_off = tail.byteslice(loc_pos + 8, 8).unpack1("Q<")
      tail_start = total_size - tail.bytesize
      rel = z64_off - tail_start
      if rel.negative? || rel + 56 > tail.bytesize || tail.byteslice(rel, 4) != "PK\x06\x06".b
        raise Error, "ZIP64 EOCD outside tail buffer"
      end

      cd_size, cd_offset = tail.byteslice(rel + 40, 16).unpack("Q<Q<")
    end

    if cd_offset.negative? || cd_size.negative? || cd_offset + cd_size > total_size || cd_size > MAX_CD_BYTES
      raise Error, "invalid ZIP central directory bounds"
    end

    [ cd_offset, cd_size ]
  end

  def parse_central_directory(cd_bytes)
    entries = []
    pos = 0
    len = cd_bytes.bytesize
    while pos + 46 <= len
      break unless cd_bytes.byteslice(pos, 4) == "PK\x01\x02".b

      _vm, _vn, _fl, comp_type, _mt, _md, _crc, comp_size, uncomp_size,
        name_len, extra_len, comment_len, _disk, _iattr, eattr, local_off =
        cd_bytes.byteslice(pos + 4, 42).unpack("vvvvvvVVVvvvvvVV")

      name_start = pos + 46
      name_end = name_start + name_len
      extra_end = name_end + extra_len
      next_pos = extra_end + comment_len
      raise Error, "truncated ZIP central directory entry" if next_pos > len

      filename = cd_bytes.byteslice(name_start, name_len).force_encoding(Encoding::UTF_8)
      filename = filename.scrub unless filename.valid_encoding?

      if comp_size == 0xFFFFFFFF || uncomp_size == 0xFFFFFFFF || local_off == 0xFFFFFFFF
        extra = cd_bytes.byteslice(name_end, extra_len)
        ep = 0
        while ep + 4 <= extra.bytesize
          eid, esz = extra.byteslice(ep, 4).unpack("vv")
          ep += 4
          break if ep + esz > extra.bytesize

          if eid == 0x0001
            zp = ep
            if uncomp_size == 0xFFFFFFFF && zp + 8 <= ep + esz
              uncomp_size = extra.byteslice(zp, 8).unpack1("Q<")
              zp += 8
            end
            if comp_size == 0xFFFFFFFF && zp + 8 <= ep + esz
              comp_size = extra.byteslice(zp, 8).unpack1("Q<")
              zp += 8
            end
            if local_off == 0xFFFFFFFF && zp + 8 <= ep + esz
              local_off = extra.byteslice(zp, 8).unpack1("Q<")
            end
            break
          end
          ep += esz
        end
      end

      entries << CDEntry.new(filename:, compress_type: comp_type, comp_size:, uncomp_size:, local_header_offset: local_off, external_attr: eattr)
      raise Error, "ZIP exceeds entry limit" if entries.size > MAX_CD_ENTRIES

      pos = next_pos
    end
    entries
  end

  def filter_go_entries(entries, prefix)
    seen = {}
    nested_mods = {}
    candidates = []

    entries.each do |entry|
      next if entry.filename.end_with?("/")
      raise Error, "invalid ZIP archive prefix" unless entry.filename.start_with?(prefix)

      rel = entry.filename.delete_prefix(prefix)
      clean = Pathname.new(rel).cleanpath.to_s
      if rel.empty? || clean != rel || rel.start_with?("/", "../") || rel.include?("\\") || seen[rel]
        raise Error, "invalid ZIP archive path"
      end

      mode = (entry.external_attr >> 16) & 0o170000
      next unless mode == 0 || mode == 0o100000

      seen[rel] = true
      if rel != "go.mod" && File.basename(rel) == "go.mod"
        nested_mods[File.dirname(rel)] = true
        next
      end
      next unless rel == "go.mod" || rel.end_with?(".go")
      next if rel != "go.mod" && skip_go_path?(rel)
      next if entry.uncomp_size > SINGLE_FILE_CAP

      candidates << [ rel, entry ]
    end

    total_uncomp = 0
    candidates.each_with_object([]) do |(rel, entry), selected|
      next if rel != "go.mod" && in_nested_module?(rel, nested_mods)
      raise Error, "module exceeds 6 MiB Go source cap" if total_uncomp + entry.uncomp_size > GO_SOURCE_CAP

      total_uncomp += entry.uncomp_size
      selected << [ rel, entry ]
    end
  end

  private

  def proxy_url(module_path, version, suffix)
    raise Error, "invalid module version: #{version}" unless VERSION_PATTERN.match?(version.to_s)

    "#{@proxy_host}/#{self.class.escape_module_path(module_path)}/@v/#{self.class.escape_module_path(version)}#{suffix}"
  end

  def validate_allowed_url!(raw_url)
    uri = URI.parse(raw_url)
    raise Error, "disallowed scheme" unless uri.scheme == "https"
    raise Error, "userinfo disallowed" if uri.userinfo
    raise Error, "disallowed host: #{uri.host}" unless @allowed_hosts.include?(uri.host&.downcase)

    uri
  rescue URI::InvalidURIError
    raise Error, "invalid URL"
  end

  def allowed_request(method, raw_url, headers: {}, max_bytes: MAX_NON_RANGE_ZIP)
    addr = raw_url
    (MAX_REDIRECTS + 1).times do
      uri = validate_allowed_url!(addr)
      conn = Faraday.new(request: { open_timeout: 4, timeout: @timeout })
      response = conn.run_request(method, uri.to_s, nil, { "User-Agent" => USER_AGENT }.merge(headers))
      if [ 301, 302, 307, 308 ].include?(response.status) && response.headers["location"].present?
        addr = URI.join(uri.to_s, response.headers["location"]).to_s
        next
      end
      body = method == :head ? "".b : response.body.to_s.b
      raise Error, "response exceeds size limit" if max_bytes.positive? && body.bytesize > max_bytes

      return [ response.status, response.headers.transform_keys(&:downcase), body, addr ]
    end
    raise Error, "too many redirects"
  end

  def fetch_vanity_html(raw_url)
    addr = raw_url
    (MAX_VANITY_REDIRECTS + 1).times do
      uri = URI.parse(addr)
      return nil unless uri.scheme == "https" && uri.userinfo.nil? && [ nil, 443 ].include?(uri.port)
      return nil unless self.class.valid_vanity_host?(uri.host)

      addresses = Array(@dns_resolver.call(uri.host))
      return nil if addresses.empty? || addresses.any? { !self.class.public_ip?(it) }

      # Pin the socket directly to a validated public IP while keeping uri.host for TLS SNI and Host header.
      http = Net::HTTP.new(uri.host, 443)
      http.ipaddr = addresses.first
      http.use_ssl = true
      http.verify_mode = OpenSSL::SSL::VERIFY_PEER
      http.open_timeout = 3
      http.read_timeout = 6

      request = Net::HTTP::Get.new(uri.request_uri, { "User-Agent" => USER_AGENT })
      response = http.request(request)
      if [ 301, 302, 307, 308 ].include?(response.code.to_i) && response["location"].present?
        addr = URI.join(uri.to_s, response["location"]).to_s
        next
      end
      return nil unless response.code.to_i == 200

      return response.body.to_s.byteslice(0, VANITY_MAX_BYTES).force_encoding(Encoding::UTF_8).scrub
    end
    nil
  rescue Faraday::Error, Net::OpenTimeout, Net::ReadTimeout, Net::HTTPError, OpenSSL::SSL::SSLError, Resolv::ResolvError, URI::InvalidURIError, SocketError, SystemCallError
    nil
  end

  def extract_from_full_zip(data, prefix, stats)
    cd_offset, cd_size = parse_eocd_range(data, data.bytesize)
    entries = parse_central_directory(data.byteslice(cd_offset, cd_size))
    selected = filter_go_entries(entries, prefix)
    raw_files = {}
    selected.each do |rel, entry|
      raw_files[rel] = decompress_local_entry(data, entry.local_header_offset, entry)
    end
    build_module_sources(raw_files, stats)
  end

  def fetch_selected_spans(final_url, entries, selected, cd_offset, stats)
    all_offsets = (entries.map(&:local_header_offset) + [ cd_offset ]).uniq.sort
    next_offset = all_offsets.each_cons(2).to_h

    spans = selected.sort_by { |_, entry| entry.local_header_offset }.map do |rel, entry|
      start_off = entry.local_header_offset
      end_off = next_offset.fetch(start_off) { [ cd_offset, start_off + 512 + entry.filename.bytesize + entry.comp_size ].min }
      [ start_off, end_off, rel, entry ]
    end

    groups = []
    spans.each do |start_off, end_off, rel, entry|
      if groups.any? && start_off - groups.last[1] <= RANGE_MERGE_GAP && (end_off - groups.last[0]) <= MAX_RANGE_SPAN
        groups.last[1] = [ groups.last[1], end_off ].max
        groups.last[2] << [ rel, entry ]
      else
        groups << [ start_off, end_off, [ [ rel, entry ] ] ]
      end
    end

    raw_files = {}
    groups.each do |g_start, g_end, items|
      next if g_end <= g_start

      st, _h, chunk = allowed_request(:get, final_url, headers: { "Range" => "bytes=#{g_start}-#{g_end - 1}" }, max_bytes: MAX_RANGE_SPAN + 64 * 1024)
      stats[:range_requests] += 1
      stats[:bytes_transferred] += chunk.bytesize
      raise Error, "proxy Range payload returned HTTP #{st}" unless st == 206

      items.each do |rel, entry|
        raw_files[rel] = decompress_local_entry(chunk, entry.local_header_offset - g_start, entry)
      end
    end
    raw_files
  end

  def decompress_local_entry(buffer, rel_offset, entry)
    if rel_offset.negative? || rel_offset + 30 > buffer.bytesize || buffer.byteslice(rel_offset, 4) != "PK\x03\x04".b
      raise Error, "invalid local ZIP header"
    end

    name_len, extra_len = buffer.byteslice(rel_offset + 26, 4).unpack("vv")
    data_start = rel_offset + 30 + name_len + extra_len
    data_end = data_start + entry.comp_size
    raise Error, "truncated local ZIP payload" if data_start.negative? || data_end > buffer.bytesize

    raw = buffer.byteslice(data_start, entry.comp_size)
    case entry.compress_type
    when 0
      raise Error, "ZIP file exceeds single-file cap" if raw.bytesize > SINGLE_FILE_CAP

      raw
    when 8
      inflated = inflate_bounded(raw, SINGLE_FILE_CAP)
      inflated
    else
      raise Error, "unsupported ZIP compression #{entry.compress_type}"
    end
  end

  def inflate_bounded(raw, max_bytes)
    stream = Zlib::Inflate.new(-Zlib::MAX_WBITS)
    out = "".b
    chunk = stream.inflate(raw)
    out << chunk
    raise Error, "inflated ZIP file exceeds single-file cap" if out.bytesize > max_bytes

    out << stream.finish
    raise Error, "inflated ZIP file exceeds single-file cap" if out.bytesize > max_bytes

    out
  ensure
    stream&.close
  end

  def build_module_sources(raw_files, stats)
    go_mod = raw_files.delete("go.mod")
    raise Error, "missing go.mod in module archive" if go_mod.blank?

    go_mod_text = go_mod.force_encoding(Encoding::UTF_8).scrub
    files = raw_files.transform_values { it.force_encoding(Encoding::UTF_8).scrub }
    stats[:go_files] = files.size
    ModuleSources.new(go_mod: go_mod_text, files:, stats:)
  end

  def skip_go_path?(rel)
    parts = rel.split("/")
    parts[0...-1].any? { it.empty? || it == "vendor" || it == "testdata" || it.start_with?(".", "_") } ||
      parts.last.start_with?(".", "_")
  end

  def in_nested_module?(rel, nested_mods)
    return false if nested_mods.empty?

    dir = File.dirname(rel)
    until dir == "." || dir.empty?
      return true if nested_mods[dir]

      dir = File.dirname(dir)
    end
    false
  end
end
